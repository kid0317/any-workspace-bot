import asyncio
import pathlib
import tempfile
import unittest
import json
import subprocess
import sys
import os
from common import ProtocolRunner


class ProtocolTests(unittest.IsolatedAsyncioTestCase):
    async def test_native_terminal_not_inferred_from_acceptance(self):
        class Backend:
            async def configure(self, c, key): return {'sdk_version': 'fixture'}
            async def execute(self, c, p, event):
                await event('native.session', {'session_id': 'real-id'})
                return {'status': 'completed', 'native_terminal': True, 'session_id': 'real-id', 'final_text': 'answer'}
            async def close(self): pass
        with tempfile.TemporaryDirectory() as d:
            frames=[];r=ProtocolRunner(Backend(), 'fixture-key', frames.append)
            await r.dispatch({'id': 1, 'method': 'configure', 'params': {'profile_id':'p','model':'m','cwd':d,'state_dir':d,'base_url':'https://example.invalid','process_generation':'g'}})
            await r.dispatch({'id':2,'method':'run','params':{'run_id':'r','prompt':'hello'}})
            self.assertTrue(frames[-1]['result']['accepted'])
            await r.task
            terminal=[f for f in frames if f.get('event')=='run.terminal']
            self.assertEqual(len(terminal),1)
            self.assertEqual(terminal[0]['data']['session_id'],'real-id')
            self.assertEqual(terminal[0]['run_id'],'r')
            self.assertEqual(terminal[0]['process_generation'],'g')


class StdioTests(unittest.TestCase):
    def test_large_legal_frame_and_following_close(self):
        script = '''import asyncio
from common import serve
class Backend:
 async def configure(self,c,key): return {'sdk_version':'fixture'}
 async def execute(self,c,p,event):
  await event('native.session',{'session_id':'large-id'})
  return {'status':'completed','native_terminal':True,'session_id':'large-id','final_text':p['prompt']}
 async def close(self): pass
asyncio.run(serve(Backend()))
'''
        with tempfile.TemporaryDirectory() as directory:
            process = subprocess.Popen([sys.executable, '-c', script], cwd=pathlib.Path(__file__).parent, env={**os.environ,'ANYBOT_PROVIDER_KEY':'synthetic'}, stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)
            try:
                def send(frame):
                    process.stdin.write(json.dumps(frame)+'\n');process.stdin.flush()
                send({'id':1,'method':'configure','params':{'profile_id':'p','model':'m','cwd':directory,'state_dir':directory,'base_url':'https://example.invalid','process_generation':'g'}})
                self.assertIn('result',json.loads(process.stdout.readline()))
                payload = 'x'*(8*1024*1024+1024)
                send({'id':2,'method':'run','params':{'run_id':'large','prompt':payload}})
                while True:
                    line = process.stdout.readline()
                    self.assertTrue(line, 'runner rejected a legal large frame')
                    frame = json.loads(line)
                    if frame.get('event') == 'run.terminal':
                        self.assertEqual(frame['data']['final_text'],payload);break
                send({'id':3,'method':'close'})
                while True:
                    frame=json.loads(process.stdout.readline())
                    if frame.get('id')==3:break
                self.assertIn('result',frame)
            finally:
                process.stdin.close()
                if process.poll() is None:
                    try:process.wait(timeout=5)
                    except subprocess.TimeoutExpired:process.kill();process.wait()
                process.stdout.close();process.stderr.close()


if __name__ == '__main__': unittest.main()
