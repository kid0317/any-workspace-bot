import importlib.util
import json
from pathlib import Path
import tempfile
import unittest
from types import SimpleNamespace

spec=importlib.util.spec_from_file_location('claude_backend',Path(__file__).parent/'claude/backend.py')
backend=importlib.util.module_from_spec(spec)
spec.loader.exec_module(backend)

class ProjectTests(unittest.TestCase):
    def test_project_permissions_are_accepted_but_cannot_override_route(self):
        with tempfile.TemporaryDirectory() as d:
            folder=Path(d)/'.claude';folder.mkdir()
            p=folder/'settings.json';c={'cwd':d,'model':'glm-5.3'}
            for value in ({'env':{'ANTHROPIC_API_KEY':'wrong'}},{'model':'wrong-model'}):
                p.write_text(json.dumps(value))
                with self.assertRaises(ValueError): backend.validate_project_settings(c)
            p.write_text(json.dumps({'includeCoAuthoredBy':False}))
            backend.validate_project_settings(c)
            for value in ({'permissions':{'allow':['Bash(*)']}},{'permissionMode':'bypassPermissions'}):
                p.write_text(json.dumps(value));backend.validate_project_settings(c)

if __name__=='__main__': unittest.main()


class RuntimeContextTests(unittest.IsolatedAsyncioTestCase):
    async def test_official_preset_keeps_authoritative_host_context(self):
        captured={}
        def options(**kw):captured.update(kw);return kw
        class Client:
            def __init__(self,**kw):pass
            async def connect(self):raise RuntimeError('fixture-stop-before-query')
            async def disconnect(self):pass
        b=backend.Backend()
        b.key='fixture-key'
        b.sdk=SimpleNamespace(ClaudeAgentOptions=options,ClaudeSDKClient=Client)
        c={'model':'glm-5.3','cwd':'/fixture','state_dir':'/fixture/state','runtime_executable':'/fixture/claude','base_url':'https://example.invalid','system_prompt_append':'Engine=claude; Provider=glm; Model=glm-5.3. Current host route wins over historical project defaults.'}
        with self.assertRaisesRegex(RuntimeError,'fixture-stop-before-query'):
            await b.execute(c,{'prompt':'hello'},None)
        self.assertEqual(captured['system_prompt'],{'type':'preset','preset':'claude_code','append':c['system_prompt_append']})
