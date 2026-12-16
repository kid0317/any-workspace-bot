import importlib.util
from pathlib import Path
import unittest
import hashlib
import tempfile
from types import SimpleNamespace
from unittest.mock import AsyncMock,patch

spec=importlib.util.spec_from_file_location('native_acp',Path(__file__).parent/'antigravity/acp_backend.py')
m=importlib.util.module_from_spec(spec);spec.loader.exec_module(m)

class NativeACPTests(unittest.IsolatedAsyncioTestCase):
    async def test_family_model_matches_current_config_without_switching_to_a_variant(self):
        b=m.Backend();requests=[]
        async def rpc(method,p):
            requests.append(method)
            if method=='session/new':return {'sessionId':'s','models':{'currentModelId':'family-low'},'configOptions':[{'id':'model','currentValue':'family'}]}
            return {'stopReason':'end_turn'}
        b.rpc=rpc
        async def event(kind,data):pass
        result=await b.execute({'cwd':'/workspace','model':'family'},{'prompt':'hello'},event)
        self.assertEqual(result['status'],'completed')
        self.assertEqual(requests,['session/new','session/prompt'])

    async def test_usage_maps_actual_terminal_tokens_and_preserves_native_source(self):
        b=m.Backend();events=[]
        usage={'inputTokens':11,'outputTokens':7,'cachedReadTokens':3,'cachedWriteTokens':0,'thoughtTokens':2,'totalTokens':18}
        async def rpc(method,p):
            if method=='session/new':return {'sessionId':'s','models':{'currentModelId':'native-model'}}
            return {'stopReason':'end_turn','usage':usage}
        b.rpc=rpc
        async def event(kind,data):events.append((kind,data))
        await b.execute({'cwd':'/workspace','model':'native-model'},{'prompt':'hello'},event)
        actuals=[data['raw'] for kind,data in events if kind=='usage']
        self.assertEqual(len(actuals),1,'terminal Usage was dropped')
        actual=actuals[0]
        self.assertEqual(actual['prompt_token_count'],11)
        self.assertEqual(actual['candidates_token_count'],7)
        self.assertEqual(actual['cached_content_token_count'],3)
        self.assertEqual(actual['native_acp'],usage)

    async def test_existing_unified_session_selects_its_file_store_without_copying_credentials(self):
        with tempfile.TemporaryDirectory() as root:
            root=Path(root);binary=root/'agy';binary.write_bytes(b'fixture-runtime')
            auth=root/'account';auth.mkdir()
            session=auth/'antigravity-oauth-token-unified-session'
            config={'runtime_executable':str(binary),'runtime_sha256':hashlib.sha256(binary.read_bytes()).hexdigest(),'auth_state_dir':str(auth),'cwd':str(root),'runtime_version':'1.5.31'}
            for existing in (False,True):
                if existing:session.write_text('fixture-session-metadata')
                b=m.Backend();b.read_loop=AsyncMock()
                b.rpc=AsyncMock(return_value={'protocolVersion':1,'authMethods':[{'id':'oauth-personal'}],'agentCapabilities':{'loadSession':True,'mcpCapabilities':{'http':True}}})
                proc=SimpleNamespace(returncode=0,wait=AsyncMock(return_value=0))
                with patch.object(m.asyncio,'create_subprocess_exec',AsyncMock(return_value=proc)) as spawn:
                    await b.configure(config,'')
                    env=spawn.call_args.kwargs['env']
                    self.assertEqual(env.get('AGY_CLI_FORCE_FILE_TOKEN_STORAGE'),'1' if existing else None)
                    self.assertFalse(any(name in env for name in ('SSH_CONNECTION','GEMINI_API_KEY','ANYBOT_PROVIDER_KEY')))
                    await b.close()
                if existing:self.assertEqual(session.read_text(),'fixture-session-metadata')

    async def test_effort_uses_advertised_choice_and_confirms_setting(self):
        b=m.Backend();requests=[]
        async def rpc(method,p):
            requests.append((method,p))
            if method=='session/new':return {'sessionId':'s','models':{'currentModelId':'native-model'},'configOptions':[{'id':'thought_level','currentValue':'low','options':[{'value':'low','name':'Low'},{'value':'extra','name':'Extra'}]}]}
            if method=='session/set_config_option':return {'configOptions':[{'id':'thought_level','currentValue':p['value']}]}
            return {'stopReason':'end_turn'}
        b.rpc=rpc
        async def event(kind,data):pass
        result=await b.execute({'cwd':'/workspace','model':'native-model','reasoning_effort':'xhigh'},{'prompt':'hello'},event)
        self.assertEqual(result['status'],'completed')
        self.assertEqual(requests[1],('session/set_config_option',{'sessionId':'s','configId':'thought_level','value':'extra'}))
        with self.assertRaisesRegex(ValueError,'native_reasoning_effort_unavailable'):
            await b.execute({'cwd':'/workspace','model':'native-model','reasoning_effort':'max'},{'prompt':'hello'},event)

    async def test_resume_suppresses_old_history_and_uses_new_http_capability(self):
        b=m.Backend();events=[];requests=[]
        async def event(kind,data):events.append((kind,data))
        async def rpc(method,p):
            requests.append((method,p))
            if method=='session/load':
                await b.update({'sessionId':'native-id','update':{'sessionUpdate':'agent_message_chunk','content':{'type':'text','text':'OLD HISTORY'}}})
                return {'models':{'currentModelId':'native-model','availableModels':[{'modelId':'native-model'}]}}
            if method=='session/prompt':
                await b.update({'sessionId':'native-id','update':{'sessionUpdate':'agent_message_chunk','content':{'type':'text','text':'tool preamble'}}})
                await b.update({'sessionId':'native-id','update':{'sessionUpdate':'tool_call','toolCallId':'tool-1'}})
                await b.update({'sessionId':'native-id','update':{'sessionUpdate':'agent_message_chunk','content':{'type':'text','text':'new answer'}}})
                return {'stopReason':'end_turn'}
            return {}
        b.rpc=rpc
        config={'model':'native-model','cwd':'/workspace','system_prompt_append':'host facts'}
        params={'prompt':'hello','resume_session_id':'native-id','tools':{'endpoint':'http://127.0.0.1:19000/mcp','capability':'fresh-run-cap','names':['doc_read']}}
        result=await b.execute(config,params,event)
        self.assertEqual(result['status'],'completed');self.assertTrue(result['native_terminal'])
        self.assertEqual(result['final_text'],'new answer')
        self.assertNotIn('OLD HISTORY',str(events))
        loads=[p for method,p in requests if method=='session/load']
        self.assertTrue(loads)
        self.assertTrue(all(p['mcpServers'][0]['headers'][0]['value']=='Bearer fresh-run-cap' for p in loads))
        self.assertFalse(any(kind=='usage' for kind,_ in events))
        self.assertEqual([method for method,_ in requests],['session/load','session/prompt'])

    async def test_cancel_ack_is_not_a_completed_turn(self):
        b=m.Backend();b.session_id='native-id';b.active=True;sent=[]
        async def send(message):sent.append(message)
        b.send=send
        await b.interrupt()
        self.assertEqual(sent[0]['method'],'session/cancel')
        self.assertNotIn('id',sent[0])
        self.assertEqual(m.terminal_state('cancelled'),'interrupted')
        self.assertEqual(m.terminal_state('max_tokens'),'failed')
        self.assertEqual(m.terminal_state('end_turn'),'completed')

    async def test_unavailable_model_is_not_replaced_with_default(self):
        b=m.Backend();requests=[]
        async def rpc(method,p):
            requests.append(method)
            return {'sessionId':'native-id','models':{'currentModelId':'other','availableModels':[{'modelId':'other'}]}}
        b.rpc=rpc
        async def event(kind,data):pass
        with self.assertRaisesRegex(ValueError,'native_model_not_advertised'):
            await b.execute({'cwd':'/workspace','model':'required-model'},{'prompt':'hello'},event)
        self.assertNotIn('session/prompt',requests)

    async def test_cancel_before_prompt_does_not_claim_native_terminal(self):
        b=m.Backend();b.stop_requested=True;requests=[]
        async def rpc(method,p):
            requests.append(method)
            return {'sessionId':'native-id','models':{'currentModelId':'native-model'}}
        b.rpc=rpc
        async def event(kind,data):pass
        result=await b.execute({'cwd':'/workspace','model':'native-model'},{'prompt':'hello'},event)
        self.assertFalse(result['native_terminal'])
        self.assertEqual(result['status'],'interrupted')
        self.assertNotIn('session/prompt',requests)

if __name__=='__main__':unittest.main()
