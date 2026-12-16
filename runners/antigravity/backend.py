"""Official Antigravity Python SDK with one pinned loopback model adapter."""
import asyncio
import base64
import hashlib
import importlib.metadata
import os
from pathlib import Path
import uuid
from auth_proxy import PinnedRelay
from common import run_tools, input_parts


def terminal_status(is_idle,steps,stop_reason):
    if not is_idle: return 'unknown',False
    if stop_reason!='UNSPECIFIED': return 'failed',True
    last_error=completion=-1
    for index,step in enumerate(steps):
        if step.depth!=0 or step.parent_trajectory_id: continue
        if step.status.value=='ERROR': last_error=index
        if step.status.value=='DONE' and (step.type.value=='FINISH' or step.is_complete_response): completion=index
    return ('succeeded' if completion>last_error else 'failed'),True


def final_response_text(steps):
    for step in reversed(steps):
        if step.depth==0 and not step.parent_trajectory_id and step.status.value=='DONE' and step.is_complete_response and step.source.value=='MODEL':
            return step.content
    return ''


class Backend:
    def __init__(self):
        self.agent=self.response=self.relay=None
        self.native=None
        self.stop_requested=False

    async def configure(self,c,key):
        if c.get('auth_mode')=='local_login':
            from acp_backend import Backend as NativeBackend
            self.native=NativeBackend()
            return await self.native.configure(c,key)
        import google.antigravity as sdk
        harness=Path(sdk.__file__).parent/'bin'/'localharness'
        version=importlib.metadata.version('google-antigravity')
        digest=hashlib.sha256(harness.read_bytes()).hexdigest()
        if version!=c['sdk_version'] or digest!=c['runtime_sha256'] or harness.resolve()!=Path(c['runtime_executable']).resolve():
            raise ValueError('runtime_identity_mismatch')
        self.relay=PinnedRelay(c['base_url'],c['model'],key,normalize_tool_choice=True,request_timeout=c.get('model_request_timeout_ms',18000000)/1000)
        self.relay.start()
        return {'sdk_version':version,'runtime_version':c['runtime_version'],'runtime_sha256':digest}

    async def execute(self,c,p,event):
        if self.native:return await self.native.execute(c,p,event)
        from google.antigravity import Agent,LocalOpenAIAgentConfig,types,Image
        from google.antigravity.hooks import policy
        tools=run_tools(p)
        # Autonomous mode cannot ask a host UI question. All executable native
        # tools, including the legacy directory tools, remain available.
        visible=[tool for tool in types.BuiltinTools.all_tools() if tool!=types.BuiltinTools.ASK_QUESTION]
        env={name:'' for name in os.environ if name not in {'PATH','HOME','LANG','LC_ALL','TMPDIR','SSL_CERT_FILE','SSL_CERT_DIR'}}
        env.update(ANTIGRAVITY_HARNESS_PATH=c['runtime_executable'],GEMINI_API_KEY='',GOOGLE_GEMINI_BASE_URL='')
        mcp_servers=[]
        policies=[policy.allow_all()]
        if tools:
            server=types.McpStreamableHttpServer(name='feishu',url=tools['endpoint'],headers={'Authorization':'Bearer '+tools['capability']},enabled_tools=tools['names'],force_all_tools_eager=True)
            mcp_servers.append(server)
        skill_paths=[c['skills_path']] if c.get('skills_path') else []
        if c.get('reply_skill_path'):
            skill_paths.append(str(Path(c['reply_skill_path']).parent))
        config=LocalOpenAIAgentConfig(model=c['model'],base_url=self.relay.base_url,workspaces=[c['cwd']],
            app_data_dir=str(Path(c['state_dir'])/'sdk-data'),save_dir=str(Path(c['state_dir'])/'trajectories'),conversation_id=p.get('resume_session_id') or str(uuid.uuid4()),
            session_continuation_mode=types.SessionContinuationMode.RESUME if p.get('resume_session_id') else types.SessionContinuationMode.CREATE_ONLY,
            capabilities=types.CapabilitiesConfig(enabled_tools=visible,enable_subagents=True,agent_behavior=types.AgentBehavior.AUTONOMOUS,run_command_config=types.RunCommandConfig(enable_sandbox=False)),
            policies=policies,
            mcp_servers=mcp_servers,tools=[],env=env,skills_paths=skill_paths,
            system_instructions=types.TemplatedSystemInstructions(sections=[types.SystemInstructionSection(content=c['system_prompt_append'])]) if c.get('system_prompt_append') else None,
            retry_config=types.RetryConfig(api_retry=types.ModelAPIRetryConfig(max_retries=0),model_output_retry=types.ModelOutputRetryConfig(max_retries=0)))
        agent=Agent(config);self.agent=agent;self.stop_requested=False
        previous=os.getcwd();os.chdir(c['cwd'])
        try:
            await agent.__aenter__()
            conversation=agent.conversation
            session_id=''
            async def session():
                nonlocal session_id
                actual=conversation.conversation_id
                if actual and actual!=session_id:
                    session_id=actual;await event('native.session',{'session_id':actual})
            start=len(conversation.history)
            parts=input_parts(c,p)
            prompt=[Image(data=base64.b64decode(part['data']),mime_type=part['mime']) if part['type']=='image' else part['text'] for part in parts]
            if not any(part['type']=='image' for part in parts):prompt=''.join(prompt)
            response=await agent.chat(prompt);self.response=response
            await session()
            if self.stop_requested: await response.cancel()
            try:
                async for chunk in response.chunks:
                    await session()
                    if isinstance(chunk,types.Text): await event('text.delta',{'delta':chunk.text})
                    elif isinstance(chunk,(types.ToolCall,types.ToolResult)):
                        data=chunk.model_dump(mode='json');data['stage']='start' if isinstance(chunk,types.ToolCall) else 'result'
                        await event('native.tool',data)
            except types.AntigravityCancelledError:
                await session()
                return {'status':'interrupted','native_terminal':conversation.is_idle,'session_id':session_id,'final_text':'','native_stop_reason':response.stop_reason.value}
            await session()
            steps=conversation.history[start:]
            status,native=terminal_status(conversation.is_idle,steps,response.stop_reason.value)
            usage=response.usage_metadata
            await event('usage',{'raw':usage.model_dump(mode='json') if usage else None})
            for receipt in self.relay.receipts_after(0): await event('native.transport',receipt)
            return {'status':status,'native_terminal':native,'session_id':session_id,'final_text':final_response_text(steps),'native_stop_reason':response.stop_reason.value}
        finally:
            self.response=None
            try: await agent.__aexit__(None,None,None)
            finally: self.agent=None;os.chdir(previous)

    async def interrupt(self):
        if self.native:return await self.native.interrupt()
        self.stop_requested=True
        if self.response: await self.response.cancel()
        elif self.agent and self.agent.is_started: await self.agent.conversation.cancel()

    async def close(self):
        if self.native:
            await self.native.close();self.native=None
        if self.relay:
            await asyncio.to_thread(self.relay.close)
            self.relay=None
