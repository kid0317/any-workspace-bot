"""Pinned official Claude Python SDK; one native query at a time."""
import asyncio
import hashlib
import importlib.metadata
import json
from pathlib import Path
import subprocess
from common import MAX_FRAME, run_tools, input_parts

def validate_project_settings(c):
    for name in ('settings.json','settings.local.json'):
        path=Path(c['cwd'])/'.claude'/name
        if not path.exists(): continue
        settings=json.loads(path.read_text())
        if settings.get('apiKeyHelper') or settings.get('model') not in (None,c['model']) or any(k.startswith(('ANTHROPIC_','CLAUDE_CODE_SUBAGENT_MODEL')) for k in settings.get('env',{})):
            raise ValueError('project_profile_conflict')


class Backend:
    def __init__(self):
        self.client = None
        self.stop_requested = False

    async def configure(self,c,key):
        import claude_agent_sdk as sdk
        version=importlib.metadata.version('claude-agent-sdk')
        if version!=c['sdk_version'] or hashlib.sha256(Path(c['runtime_executable']).read_bytes()).hexdigest()!=c['runtime_sha256']:
            raise ValueError('runtime_identity_mismatch')
        actual=subprocess.run([c['runtime_executable'],'--version'],capture_output=True,text=True,timeout=10,check=True).stdout.strip()
        if actual!=c['runtime_version']+' (Claude Code)':
            raise ValueError('runtime_version_mismatch')
        # Explicit project sources can provide instructions, never routing.
        validate_project_settings(c)
        self.sdk,self.config,self.key=sdk,c,key
        return {'sdk_version':version,'runtime_version':c['runtime_version'],'runtime_sha256':c['runtime_sha256']}

    async def execute(self,c,p,event):
        sdk=self.sdk
        tools=run_tools(p)
        mcp_names={'mcp__feishu__'+name for name in tools['names']} if tools else set()
        async def permission(_name,inputs,_context):
            # The official CLI rejects bypassPermissions as root. Its supported
            # SDK callback grants every native action without a command/path gate.
            return sdk.PermissionResultAllow(updated_input=inputs)
        async def mcp_status():
            status=await client.get_mcp_status()
            def redact(value):
                value=str(value).replace(tools['capability'],'[REDACTED]')
                return value.replace(self.key,'[REDACTED]') if self.key else value
            servers=[{'name':server.get('name'),'status':server.get('status'),'error':redact(server.get('error','')),'tools':[tool.get('name') for tool in server.get('tools',[])]} for server in status.get('mcpServers',[])]
            await event('native.mcp_status',{'servers':servers})
            return next((server for server in servers if server['name']=='feishu'),None)
        native=c.get('auth_mode')=='local_login'
        env={'CLAUDE_CONFIG_DIR':c['auth_state_dir'] if native else c['state_dir'],'ANTHROPIC_API_KEY':'' if native else self.key,'ANTHROPIC_AUTH_TOKEN':'','ANTHROPIC_BASE_URL':'' if native else c['base_url'].rstrip('/')+'/apps/anthropic','CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC':'1','CLAUDE_CODE_DISABLE_AUTO_MEMORY':'1','API_TIMEOUT_MS':str(c.get('model_request_timeout_ms',18000000))}
        for name in ('ANTHROPIC_MODEL','ANTHROPIC_DEFAULT_HAIKU_MODEL','ANTHROPIC_DEFAULT_SONNET_MODEL','ANTHROPIC_DEFAULT_OPUS_MODEL','CLAUDE_CODE_SUBAGENT_MODEL'):
            env[name]=c['model']
        mcp_servers={}
        if tools:
            env['ANYBOT_RUN_CAPABILITY']=tools['capability']
            mcp_servers={'feishu':{'type':'http','url':tools['endpoint'],'headers':{'Authorization':'Bearer ${ANYBOT_RUN_CAPABILITY}'}}}
        # A credential-free shared project view supplies migrated global skills.
        skill_path=Path(c['skills_path']) if c.get('skills_path') else None
        add_dirs=[str(skill_path.parent.parent)] if skill_path and skill_path.parent.name=='.claude' and skill_path.name=='skills' else []
        options=sdk.ClaudeAgentOptions(model=c['model'],cwd=c['cwd'],cli_path=c['runtime_executable'],env=env,
            add_dirs=add_dirs,
            tools={'type':'preset','preset':'claude_code'},allowed_tools=sorted(mcp_names),mcp_servers=mcp_servers,strict_mcp_config=True,setting_sources=['project'],
            system_prompt={'type':'preset','preset':'claude_code','append':c.get('system_prompt_append','')},permission_mode='default',can_use_tool=permission,sandbox={'enabled':False},effort=c.get('reasoning_effort'),
            include_partial_messages=True,resume=p.get('resume_session_id'),fallback_model=None,max_buffer_size=MAX_FRAME,stderr=lambda _line:None)
        client=sdk.ClaudeSDKClient(options=options);self.client=client;self.stop_requested=False
        terminal={'status':'failed','native_terminal':False,'error_code':'native_terminal_missing'}
        try:
            await client.connect()
            if tools:
                await mcp_status()
            parts=input_parts(c,p)
            if any(part['type']=='image' for part in parts):
                blocks=[{'type':'image','source':{'type':'base64','media_type':part['mime'],'data':part['data']}} if part['type']=='image' else part for part in parts]
                async def prompt():
                    yield {'type':'user','message':{'role':'user','content':blocks}}
                await client.query(prompt())
            else:
                await client.query(''.join(part['text'] for part in parts))
            async for message in client.receive_response():
                data=getattr(message,'data',None)
                if isinstance(data,dict) and data.get('session_id'):
                    if data.get('model') not in (None,c['model']):
                        raise ValueError('native_model_mismatch')
                    await event('native.session',{'session_id':data['session_id']})
                    if isinstance(data.get('tools'),list):
                        await event('native.capabilities',{'tools':data['tools'],'skills':data.get('skills',[]),'slash_commands':data.get('slash_commands',[]),'permission_mode':data.get('permissionMode'),'reasoning_effort':c.get('reasoning_effort')})
                if self.stop_requested:
                    await client.interrupt();self.stop_requested=False
                stream=getattr(message,'event',None)
                if isinstance(stream,dict) and stream.get('delta',{}).get('type')=='text_delta':
                    await event('text.delta',{'delta':stream['delta'].get('text','')})
                for block in getattr(message,'content',[]) or []:
                    if isinstance(block,sdk.ToolUseBlock):
                        await event('native.tool',{'id':block.id,'name':block.name,'arguments':block.input,'stage':'start'})
                if isinstance(message,sdk.ResultMessage):
                    server=await mcp_status() if tools else None
                    reason=getattr(message,'terminal_reason',None)
                    status='failed' if message.is_error else 'completed'
                    if reason in ('aborted_streaming','aborted_tools'):
                        status='interrupted'
                    error_code='native_error' if message.is_error else ''
                    if tools and status!='interrupted' and (server is None or server['status'] in ('failed','needs-auth','disabled') or server['status']=='connected' and not set(tools['names']).issubset(server['tools'])):
                        status='failed';error_code='mcp_catalog_unavailable'
                    await event('usage',{'tokens':message.usage})
                    terminal={'status':status,'native_terminal':True,'session_id':message.session_id,'final_text':message.result or '',
                              'native_terminal_reason':reason,'error_code':error_code}
                    break
            return terminal
        finally:
            try:
                async with asyncio.timeout(10): await client.disconnect()
            finally:
                self.client=None

    async def interrupt(self):
        self.stop_requested=True
        if self.client:
            await self.client.interrupt()

    async def close(self):
        if self.client:
            await self.client.disconnect()
            self.client=None
