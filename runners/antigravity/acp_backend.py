"""Official Antigravity ACP using an existing CLI account environment."""
import asyncio
import hashlib
import json
import os
from pathlib import Path
from common import MAX_FRAME, run_tools, input_parts


def terminal_state(reason):
    if reason=='end_turn':return 'completed'
    if reason=='cancelled':return 'interrupted'
    return 'failed'


class Backend:
    def __init__(self):
        self.proc=None
        self.reader=None
        self.pending={}
        self.next_id=0
        self.write_lock=asyncio.Lock()
        self.session_id=''
        self.active=False
        self.stop_requested=False
        self.final=''
        self.event=None
        self.config={}
        self.mcp_names=set()

    async def configure(self,c,_key):
        binary=Path(c['runtime_executable'])
        if hashlib.sha256(binary.read_bytes()).hexdigest()!=c['runtime_sha256']:
            raise ValueError('runtime_identity_mismatch')
        auth=Path(c['auth_state_dir'])
        if not auth.is_absolute() or not auth.is_dir():
            raise ValueError('native_auth_environment_missing')
        self.config=dict(c)
        # Preserve the native account store, including keychain context. Never
        # create an empty account or copy tokens into this Run's directory.
        env={k:v for k,v in os.environ.items() if k in {'PATH','HOME','USER','LOGNAME','LANG','LC_ALL','TMPDIR','SSL_CERT_FILE','SSL_CERT_DIR','XDG_CONFIG_HOME','XDG_DATA_HOME','XDG_RUNTIME_DIR','DBUS_SESSION_BUS_ADDRESS'}}
        # SSH login uses the CLI's unified file store. A systemd child has no
        # SSH markers and otherwise looks in the OS keyring instead. Select the
        # existing Profile account store explicitly; never copy/read its token.
        if (auth/'antigravity-oauth-token-unified-session').is_file():
            env['AGY_CLI_FORCE_FILE_TOKEN_STORAGE']='1'
        self.proc=await asyncio.create_subprocess_exec(str(binary),'acp','--gemini_dir',str(auth.parent),'--app_data_dir',auth.name,'--disable-telemetry','--dangerously-skip-permissions',cwd=c['cwd'],env=env,stdin=asyncio.subprocess.PIPE,stdout=asyncio.subprocess.PIPE,stderr=asyncio.subprocess.DEVNULL,limit=MAX_FRAME)
        self.reader=asyncio.create_task(self.read_loop())
        try:
            init=await self.rpc('initialize',{'protocolVersion':1,'clientInfo':{'name':'any-workspace-bot','version':'native-login'},'clientCapabilities':{'fs':{'readTextFile':False,'writeTextFile':False},'terminal':False}})
            methods={x.get('id') for x in init.get('authMethods',[])}
            caps=init.get('agentCapabilities',{})
            if init.get('protocolVersion')!=1 or 'oauth-personal' not in methods:
                raise ValueError('native_login_not_advertised')
            if not caps.get('loadSession') or not caps.get('mcpCapabilities',{}).get('http'):
                raise ValueError('native_acp_capability_missing')
            # session/new/load reuse cached CLI credentials. Do not call an
            # interactive authenticate flow or --login from the Bot.
            return {'sdk_version':'','runtime_version':c['runtime_version'],'runtime_sha256':c['runtime_sha256']}
        except BaseException:
            await self.close()
            raise

    async def send(self,message):
        raw=(json.dumps({'jsonrpc':'2.0',**message},ensure_ascii=False)+'\n').encode()
        if len(raw)>MAX_FRAME:raise ValueError('frame_limit')
        async with self.write_lock:
            if self.proc is None or self.proc.returncode is not None:raise ValueError('native_process_exited')
            self.proc.stdin.write(raw);await self.proc.stdin.drain()

    async def rpc(self,method,params):
        self.next_id+=1;ident=self.next_id
        future=asyncio.get_running_loop().create_future();self.pending[ident]=future
        try:
            await self.send({'id':ident,'method':method,'params':params})
            if method=='session/prompt':return await future
            return await asyncio.wait_for(future,30)
        finally:self.pending.pop(ident,None)

    async def read_loop(self):
        try:
            while True:
                line=await self.proc.stdout.readline()
                if not line:break
                if len(line)>MAX_FRAME:raise ValueError('frame_limit')
                row=json.loads(line)
                if row.get('method'):
                    if 'id' in row:await self.callback(row)
                    elif row['method']=='session/update':await self.update(row.get('params',{}))
                else:
                    future=self.pending.get(row.get('id'))
                    if future is not None and not future.done():
                        if row.get('error'):
                            future.set_exception(ValueError('native_rpc_failed'))
                        else:future.set_result(row.get('result',{}))
        except (ValueError,RuntimeError,AttributeError,asyncio.LimitOverrunError):
            pass
        finally:
            for future in self.pending.values():
                if not future.done():future.set_exception(ValueError('native_connection_closed'))

    async def callback(self,row):
        params=row.get('params',{})
        if row['method']!='session/request_permission' or not self.active or params.get('sessionId')!=self.session_id:
            await self.send({'id':row['id'],'error':{'code':-32601,'message':'callback_not_enabled'}});return
        selected=next((x.get('optionId') for x in params.get('options',[]) if x.get('kind') in ('allow_once','allow_always')),None)
        result={'outcome':{'outcome':'selected','optionId':selected}} if selected else {'outcome':{'outcome':'cancelled'}}
        await self.send({'id':row['id'],'result':result})

    async def update(self,params):
        if not self.active or params.get('sessionId')!=self.session_id:return
        update=params.get('update',{});kind=update.get('sessionUpdate')
        if kind=='agent_message_chunk':
            content=update.get('content',{})
            if content.get('type')=='text':
                text=content.get('text','')
                if len((self.final+text).encode())>MAX_FRAME:raise ValueError('frame_limit')
                self.final+=text
                await self.event('text.delta',{'delta':text})
        elif kind in ('tool_call','tool_call_update'):
            if kind=='tool_call':self.final=''
            update=dict(update);update['stage']='start' if kind=='tool_call' else 'update'
            await self.event('native.tool',update)
        elif kind=='usage_update':
            # Preserve actual metadata. The Go mapper leaves unrecognized token
            # shapes unknown; never estimate tokens from used/cost/context limits.
            await self.event('usage',{'raw':update})

    async def execute(self,c,p,event):
        self.event=event;self.config=c;self.active=False;self.final=''
        tools=run_tools(p);servers=[];self.mcp_names=set()
        if tools:
            servers=[{'type':'http','name':'feishu','url':tools['endpoint'],'headers':[{'name':'Authorization','value':'Bearer '+tools['capability']}]}]
            self.mcp_names=set(tools['names'])
        params={'cwd':c['cwd'],'mcpServers':servers}
        if c.get('system_prompt_append'):
            params['_meta']={'antigravity':{'systemPrompt':{'append':c['system_prompt_append']}}}
        previous=p.get('resume_session_id')
        if previous:params['sessionId']=previous
        loaded=await self.rpc('session/load' if previous else 'session/new',params)
        self.session_id=previous or loaded.get('sessionId','')
        if not self.session_id:raise ValueError('native_session_missing')
        if loaded.get('sessionId') not in (None,self.session_id):raise ValueError('native_session_mismatch')
        model=c['model']
        def model_matches(value):
            # ACP exposes the family in configOptions and legacy thinking-level
            # variants in models. Both are real advertised identities.
            return model==value.get('models',{}).get('currentModelId') or any(x.get('id')=='model' and x.get('currentValue')==model for x in value.get('configOptions',[]))
        if not model_matches(loaded):
            selection=None
            for option in loaded.get('configOptions',[]):
                if option.get('id')=='model' and any(x.get('value')==model for x in option.get('options',[])):
                    selection=('session/set_config_option',{'configId':'model','value':model})
            if selection is None:
                if not any(x.get('modelId')==model for x in loaded.get('models',{}).get('availableModels',[])):
                    raise ValueError('native_model_not_advertised')
                selection=('session/set_model',{'modelId':model})
            await self.rpc(selection[0],{'sessionId':self.session_id,**selection[1]})
            # Only a changed model needs readback; load history stays suppressed.
            check=await self.rpc('session/load',{'sessionId':self.session_id,**params})
            if not model_matches(check):raise ValueError('native_model_readback_mismatch')
            loaded=check
        effort=c.get('reasoning_effort')
        if effort:
            option=next((x for x in loaded.get('configOptions',[]) if x.get('id')=='thought_level'),None)
            choices=[]
            for value in (option or {}).get('options',[]):
                choices.extend(value.get('options',[value]))
            wanted='extra' if effort=='xhigh' else effort
            choice=next((x.get('value') for x in choices if str(x.get('value','')).lower()==wanted or str(x.get('name','')).lower()==wanted),None)
            if choice is None:raise ValueError('native_reasoning_effort_unavailable')
            if option.get('currentValue')!=choice:
                configured=await self.rpc('session/set_config_option',{'sessionId':self.session_id,'configId':'thought_level','value':choice})
                if not any(x.get('id')=='thought_level' and x.get('currentValue')==choice for x in configured.get('configOptions',[])):
                    raise ValueError('native_reasoning_effort_mismatch')
        prompt=[{'type':'image','mimeType':part['mime'],'data':part['data']} if part['type']=='image' else part for part in input_parts(c,p)]
        await event('native.session',{'session_id':self.session_id})
        if self.stop_requested:
            return {'status':'interrupted','native_terminal':False,'session_id':self.session_id,'final_text':'','error_code':'cancelled_before_native_start'}
        self.active=True
        try:
            result=await self.rpc('session/prompt',{'sessionId':self.session_id,'prompt':prompt})
        finally:self.active=False
        usage=result.get('usage')
        if isinstance(usage,dict):
            # Terminal per-turn counts are authoritative; used/size updates are
            # context occupancy, never token consumption estimates.
            await event('usage',{'raw':{'prompt_token_count':usage.get('inputTokens'),'candidates_token_count':usage.get('outputTokens'),'cached_content_token_count':usage.get('cachedReadTokens'),'thoughts_token_count':usage.get('thoughtTokens'),'native_acp':usage}})
        reason=result.get('stopReason');state=terminal_state(reason)
        return {'status':state,'native_terminal':True,'session_id':self.session_id,'final_text':self.final,'native_stop_reason':reason,'error_code':'' if state in ('completed','interrupted') else 'native_turn_stopped'}

    async def interrupt(self):
        self.stop_requested=True
        if self.session_id and self.active:
            await self.send({'method':'session/cancel','params':{'sessionId':self.session_id}})

    async def close(self):
        self.active=False
        if self.proc is not None:
            if self.proc.returncode is None:self.proc.terminate()
            try:await asyncio.wait_for(self.proc.wait(),3)
            except asyncio.TimeoutError:
                self.proc.kill();await self.proc.wait()
            self.proc=None
        if self.reader is not None:
            self.reader.cancel()
            try:await self.reader
            except asyncio.CancelledError:pass
            self.reader=None
