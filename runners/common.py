"""Bound local SDK protocol; no Feishu or database code."""
import asyncio
import base64
import json
import os
import re
from pathlib import Path
import sys

# SDK/asyncio APIs require a positive integer reader limit. Legal local native
# lines have no fixed 8MiB product cutoff, matching the Go ReadBytes transport.
MAX_FRAME = sys.maxsize

def input_parts(config, params):
    parts=params.get('content')
    if parts is None:return [{'type':'text','text':params['prompt']}]
    if not isinstance(parts,list) or not parts:raise ValueError('input_part_invalid')
    result=[];total=0
    for part in parts:
        if not isinstance(part,dict):raise ValueError('input_part_invalid')
        if part.get('type')=='text' and isinstance(part.get('text'),str):
            result.append({'type':'text','text':part['text']});continue
        if part.get('type')!='image' or part.get('mime') not in ('image/png','image/jpeg','image/webp'):raise ValueError('input_part_invalid')
        path=Path(part.get('path',''))
        if not path.is_absolute() or not path.resolve().is_relative_to(Path(config['cwd']).resolve()):raise ValueError('input_image_path_invalid')
        with path.open('rb') as file:raw=file.read(5*1024*1024+1)
        total+=len(raw)
        if not raw or total>5*1024*1024:raise ValueError('image_frame_budget_exceeded')
        result.append({'type':'image','mime':part['mime'],'data':base64.b64encode(raw).decode()})
    return result


def run_tools(params):
    """Read host-only MCP connection metadata, separately from model input."""
    tools = params.get('tools')
    if tools is None:
        return None
    if (not isinstance(tools, dict)
            or not isinstance(tools.get('endpoint'), str)
            or not tools['endpoint'].startswith('http://127.0.0.1:')
            or not isinstance(tools.get('capability'), str) or not tools['capability']
            or not isinstance(tools.get('names'), list) or not tools['names']
            or any(not isinstance(name, str) or not re.fullmatch('[a-z][a-z0-9_]*', name) for name in tools['names'])):
        raise ValueError('tool_connection_invalid')
    return tools


class ProtocolRunner:
    def __init__(self, backend, key, emit):
        self.backend, self.key, self.emit = backend, key, emit
        self.config = None
        self.task = None
        self.run_id = None

    async def dispatch(self, request):
        ident, method = request.get('id'), request.get('method')
        p = request.get('params', {})
        try:
            if method == 'configure':
                if self.config is not None:
                    raise ValueError('already_configured')
                native=p.get('auth_mode')=='local_login'
                for key in ('profile_id','model','cwd','state_dir','process_generation'):
                    if not isinstance(p.get(key),str) or not p[key]:
                        raise ValueError('configuration_invalid')
                for key in ('cwd','state_dir'):
                    if not Path(p[key]).is_absolute() or not Path(p[key]).is_dir():
                        raise ValueError('directory_invalid')
                if native:
                    if not isinstance(p.get('auth_state_dir'),str) or not Path(p['auth_state_dir']).is_absolute() or not Path(p['auth_state_dir']).is_dir():
                        raise ValueError('native_auth_environment_missing')
                elif not self.key or not isinstance(p.get('base_url'),str) or not p['base_url']:
                    raise ValueError('provider_key_missing')
                identity = await self.backend.configure(p,self.key)
                self.config = dict(p)
                result = {'protocol_version':1, **identity, **{k:p[k] for k in ('profile_id','model','base_url','cwd','state_dir','process_generation')}}
            elif method == 'run':
                if not self.config or self.task and not self.task.done():
                    raise ValueError('busy_or_unconfigured')
                if not isinstance(p.get('run_id'),str) or not p['run_id'] or not isinstance(p.get('prompt'),str):
                    raise ValueError('run_invalid')
                self.run_id = p['run_id']
                self.task = asyncio.create_task(self.execute(dict(p)))
                result = {'accepted':True}
            elif method == 'interrupt':
                if p.get('run_id') != self.run_id:
                    raise ValueError('run_mismatch')
                await self.backend.interrupt()
                result = {'requested':True}
            elif method == 'close':
                if self.task and not self.task.done():
                    self.task.cancel()
                    try:
                        await self.task
                    except asyncio.CancelledError:
                        pass
                await self.backend.close()
                result = {'closed':True}
            else:
                raise ValueError('method_unsupported')
            self.emit({'id':ident,'result':result})
        except Exception as error:
            code=str(error) if isinstance(error,ValueError) and re.fullmatch('[a-z_]+',str(error)) else 'runner_'+type(error).__name__.lower()
            self.emit({'id':ident,'error':{'code':code}})

    async def execute(self,p):
        owner = p['run_id']
        async def event(name,data):
            self.emit({'event':name,'run_id':owner,'process_generation':self.config['process_generation'],'data':data})
        try:
            result = await self.backend.execute(self.config,p,event)
        except asyncio.CancelledError:
            result = {'status':'interrupted','native_terminal':False,'error_code':'host_closed_without_native_terminal'}
        except Exception:
            result = {'status':'failed','native_terminal':False,'error_code':'sdk_execution_failed'}
        await event('run.terminal',result)
        self.run_id = None


async def serve(backend):
    keep = {'PATH','HOME','USER','LOGNAME','LANG','LC_ALL','TMPDIR','SSL_CERT_FILE','SSL_CERT_DIR','ANYBOT_PROVIDER_KEY','XDG_CONFIG_HOME','XDG_DATA_HOME','XDG_RUNTIME_DIR','DBUS_SESSION_BUS_ADDRESS'}
    for name in list(os.environ):
        if name not in keep:
            del os.environ[name]
    key = os.environ.get('ANYBOT_PROVIDER_KEY','')
    def emit(value):
        raw = json.dumps(value,ensure_ascii=False)
        if key:
            raw = raw.replace(key,'[REDACTED]')
        sys.stdout.write(raw+'\n')
        sys.stdout.flush()
    runner = ProtocolRunner(backend,key,emit)
    try:
        while True:
            line = await asyncio.to_thread(sys.stdin.buffer.readline)
            if not line:
                break
            if not line.endswith(b'\n'):
                raise ValueError('frame_incomplete')
            await runner.dispatch(json.loads(line))
    finally:
        await runner.dispatch({'id':'eof','method':'close'})
