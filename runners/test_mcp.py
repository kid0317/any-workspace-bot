import importlib.util
import json
from pathlib import Path
from types import SimpleNamespace
import unittest

spec = importlib.util.spec_from_file_location('claude_mcp_backend', Path(__file__).parent/'claude/backend.py')
backend = importlib.util.module_from_spec(spec)
spec.loader.exec_module(backend)


class MCPOptionsTests(unittest.IsolatedAsyncioTestCase):
    async def test_connected_server_with_missing_catalog_is_not_success(self):
        class Result:
            is_error=False;usage={};session_id='fixture-native';result='Tools are unavailable';terminal_reason=None
        class Client:
            def __init__(self,**kwargs):pass
            async def connect(self):pass
            async def get_mcp_status(self):return {'mcpServers':[{'name':'feishu','status':'connected','tools':[]}]}
            async def query(self,prompt):pass
            async def receive_response(self):yield Result()
            async def disconnect(self):pass
        b=backend.Backend();b.key='fixture-provider-key'
        b.sdk=SimpleNamespace(ClaudeAgentOptions=lambda **kwargs:kwargs,ClaudeSDKClient=Client,ResultMessage=Result,ToolUseBlock=type('ToolUseBlock',(),{}))
        async def event(name,data):pass
        c={'model':'glm-5.3','cwd':'/fixture','state_dir':'/fixture/state','runtime_executable':'/fixture/claude','base_url':'https://example.invalid'}
        result=await b.execute(c,{'prompt':'hello','tools':{'endpoint':'http://127.0.0.1:19000/mcp','capability':'fixture-secret','names':['doc_read']}},event)
        self.assertEqual(result['status'],'failed')
        self.assertEqual(result['error_code'],'mcp_catalog_unavailable')
        self.assertTrue(result['native_terminal'])

    async def test_mcp_status_evidence_omits_connection_configuration(self):
        events=[]
        class Client:
            def __init__(self,**kwargs):pass
            async def connect(self):pass
            async def get_mcp_status(self):
                return {'mcpServers':[{'name':'feishu','status':'failed','error':'inputSchema.type must be object','config':{'headers':{'Authorization':'Bearer fixture-secret'}}}]}
            async def query(self,prompt):raise RuntimeError('stop-after-status')
            async def disconnect(self):pass
        b=backend.Backend();b.key='fixture-provider-key'
        b.sdk=SimpleNamespace(ClaudeAgentOptions=lambda **kwargs:kwargs,ClaudeSDKClient=Client)
        async def event(name,data):events.append((name,data))
        c={'model':'glm-5.3','cwd':'/fixture','state_dir':'/fixture/state','runtime_executable':'/fixture/claude','base_url':'https://example.invalid'}
        with self.assertRaisesRegex(RuntimeError,'stop-after-status'):
            await b.execute(c,{'prompt':'hello','tools':{'endpoint':'http://127.0.0.1:19000/mcp','capability':'fixture-secret','names':['doc_read']}},event)
        self.assertEqual(events[0][0],'native.mcp_status')
        self.assertEqual(events[0][1]['servers'][0]['status'],'failed')
        self.assertNotIn('fixture-secret',json.dumps(events))
        self.assertNotIn('headers',json.dumps(events))

    async def test_http_tools_are_per_run_and_capability_is_not_in_mcp_argv(self):
        captured = []
        def options(**kwargs):
            captured.append(kwargs)
            return kwargs
        class Client:
            def __init__(self, **kwargs): pass
            async def connect(self): raise RuntimeError('stop-before-query')
            async def disconnect(self): pass
        b = backend.Backend()
        b.key = 'fixture-provider-key'
        b.sdk = SimpleNamespace(ClaudeAgentOptions=options, ClaudeSDKClient=Client)
        c = {'model':'glm-5.3','cwd':'/fixture','state_dir':'/fixture/state','runtime_executable':'/fixture/claude','base_url':'https://example.invalid'}
        tools = {'endpoint':'http://127.0.0.1:19000/mcp','capability':'fixture-run-secret','names':['doc_read','doc_info_get']}
        with self.assertRaisesRegex(RuntimeError, 'stop-before-query'):
            await b.execute(c, {'prompt':'hello','tools':tools}, None)
        with self.assertRaisesRegex(RuntimeError, 'stop-before-query'):
            await b.execute(c, {'prompt':'hello'}, None)
        configured, empty = captured
        self.assertEqual(configured['mcp_servers']['feishu']['type'], 'http')
        self.assertEqual(configured['mcp_servers']['feishu']['headers']['Authorization'], 'Bearer ${ANYBOT_RUN_CAPABILITY}')
        self.assertNotIn(tools['capability'], json.dumps(configured['mcp_servers']))
        self.assertEqual(configured['env']['ANYBOT_RUN_CAPABILITY'], tools['capability'])
        self.assertEqual(set(configured['allowed_tools']), {'mcp__feishu__doc_read','mcp__feishu__doc_info_get'})
        self.assertEqual(empty['mcp_servers'], {})
        self.assertNotIn('ANYBOT_RUN_CAPABILITY', empty['env'])


if __name__ == '__main__': unittest.main()
