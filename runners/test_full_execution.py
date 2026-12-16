"""Verify actual Runner configuration, not an imitation permission parser."""
import importlib.util
from pathlib import Path
from types import SimpleNamespace
import tempfile
import sys
import unittest
from unittest.mock import patch

sys.path.insert(0,str(Path(__file__).parent/'antigravity'))

def load(name,path):
    spec=importlib.util.spec_from_file_location(name,Path(__file__).parent/path)
    module=importlib.util.module_from_spec(spec);spec.loader.exec_module(module);return module

class FullClaudeTests(unittest.IsolatedAsyncioTestCase):
    async def test_complete_native_tools_permissions_and_effort(self):
        module=load('full_claude','claude/backend.py');captured={}
        def options(**kw):captured.update(kw);return kw
        class Client:
            def __init__(self,**kw):pass
            async def connect(self):raise RuntimeError('configuration-captured')
            async def disconnect(self):pass
        backend=module.Backend();backend.key='fixture'
        backend.sdk=SimpleNamespace(ClaudeAgentOptions=options,ClaudeSDKClient=Client,PermissionResultAllow=lambda **kw:kw)
        c={'model':'glm-5.3','cwd':'/workspace','state_dir':'/state','runtime_executable':'/fixture/claude','base_url':'https://example.invalid','reasoning_effort':'high'}
        with self.assertRaisesRegex(RuntimeError,'configuration-captured'):
            await backend.execute(c,{'prompt':'hello'},None)
        self.assertEqual(captured['tools'],{'type':'preset','preset':'claude_code'})
        self.assertEqual(captured['permission_mode'],'default')
        self.assertEqual(captured['sandbox'],{'enabled':False})
        self.assertEqual(captured['effort'],'high')
        for name,arguments in [('Bash',{'command':'python3 /outside/job.py && git status'}),('Write',{'file_path':'/outside/result'}),('native_future_tool',{})]:
            self.assertEqual(await captured['can_use_tool'](name,arguments,None),{'updated_input':arguments})

class FullGoogleTests(unittest.IsolatedAsyncioTestCase):
    async def test_actual_sdk_has_all_autonomous_tools_no_containment(self):
        try:
            import google.antigravity as sdk
            from google.antigravity import types
        except ImportError:self.skipTest('run with pinned Antigravity venv')
        module=load('full_google','antigravity/backend.py');captured={}
        def agent(config):captured['config']=config;raise RuntimeError('configuration-captured')
        backend=module.Backend();backend.relay=SimpleNamespace(base_url='http://127.0.0.1:19000/v1')
        with tempfile.TemporaryDirectory() as d,patch.object(sdk,'Agent',agent):
            with self.assertRaisesRegex(RuntimeError,'configuration-captured'):
                await backend.execute({'cwd':d,'state_dir':d,'model':'fixture','runtime_executable':'/fixture/harness'}, {'prompt':'hello'},None)
        c=captured['config']
        self.assertEqual(set(c.capabilities.enabled_tools),set(types.BuiltinTools)-{types.BuiltinTools.ASK_QUESTION})
        self.assertTrue(c.capabilities.enable_subagents)
        self.assertFalse(c.capabilities.run_command_config.enable_sandbox)
        self.assertEqual([p.name for p in c.policies],['allow_all'])

class FullACPTests(unittest.IsolatedAsyncioTestCase):
    async def test_unknown_native_tool_and_outside_path_are_allowed_in_current_run(self):
        module=load('full_acp','antigravity/acp_backend.py');b=module.Backend();b.active=True;b.session_id='s';sent=[]
        async def send(value):sent.append(value)
        b.send=send
        await b.callback({'id':1,'method':'session/request_permission','params':{'sessionId':'s','toolCall':{'name':'native_future_tool','rawInput':{'path':'/outside/result'}},'options':[{'kind':'allow_once','optionId':'yes'},{'kind':'reject_once','optionId':'no'}]}})
        self.assertEqual(sent[-1]['result']['outcome']['optionId'],'yes')

if __name__=='__main__':unittest.main()
