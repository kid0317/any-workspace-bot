import importlib.util
from pathlib import Path
from types import SimpleNamespace
import unittest

def load(name,path):
    spec=importlib.util.spec_from_file_location(name,Path(__file__).parent/path)
    m=importlib.util.module_from_spec(spec);spec.loader.exec_module(m);return m

class NativeClaudeTests(unittest.IsolatedAsyncioTestCase):
    async def test_native_login_references_auth_root_without_third_party_environment(self):
        m=load('native_claude_backend','claude/backend.py');captured=[]
        class Client:
            def __init__(self,options):captured.append(options)
            async def connect(self):raise RuntimeError('offline-stop')
            async def disconnect(self):pass
        b=m.Backend();b.key=''
        b.sdk=SimpleNamespace(ClaudeAgentOptions=lambda **kw:kw,ClaudeSDKClient=Client)
        c={'model':'native-model','cwd':'/workspace','state_dir':'/bot/session','runtime_executable':'/pinned/claude','auth_mode':'local_login','auth_state_dir':'/existing/claude'}
        with self.assertRaisesRegex(RuntimeError,'offline-stop'):await b.execute(c,{'prompt':'hello'},None)
        env=captured[0]['env']
        self.assertEqual(env['CLAUDE_CONFIG_DIR'],'/existing/claude')
        self.assertFalse(env.get('ANTHROPIC_API_KEY'))
        self.assertFalse(env.get('ANTHROPIC_BASE_URL'))
        self.assertEqual(captured[0]['model'],'native-model')
        self.assertEqual(env['API_TIMEOUT_MS'],'18000000')
        c['model_request_timeout_ms']=4321
        with self.assertRaisesRegex(RuntimeError,'offline-stop'):await b.execute(c,{'prompt':'hello'},None)
        self.assertEqual(captured[-1]['env']['API_TIMEOUT_MS'],'4321')

if __name__=='__main__':unittest.main()
