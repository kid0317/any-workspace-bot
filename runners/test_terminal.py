import importlib.util
from pathlib import Path
from types import SimpleNamespace as V
import sys
import unittest

sys.path.insert(0,str(Path(__file__).parent/'antigravity'))
spec=importlib.util.spec_from_file_location('agy_backend',Path(__file__).parent/'antigravity/backend.py')
backend=importlib.util.module_from_spec(spec)
spec.loader.exec_module(backend)

def step(text,status='DONE',complete=True):
    return V(depth=0,parent_trajectory_id='',status=V(value=status),type=V(value='RESPONSE'),is_complete_response=complete,source=V(value='MODEL'),content=text)

class TerminalTests(unittest.TestCase):
    def test_idle_and_eof_do_not_alone_prove_success(self):
        self.assertEqual(backend.terminal_status(False,[step('answer')],'UNSPECIFIED'),('unknown',False))
        self.assertEqual(backend.terminal_status(True,[],'UNSPECIFIED'),('failed',True))
        self.assertEqual(backend.terminal_status(True,[step('answer'),step('error','ERROR',False)],'UNSPECIFIED'),('failed',True))

    def test_final_is_last_completed_root_answer(self):
        rows=[step('progress',complete=False),step('first'),step('actual final')]
        self.assertEqual(backend.final_response_text(rows),'actual final')
        self.assertEqual(backend.terminal_status(True,rows,'UNSPECIFIED'),('succeeded',True))

if __name__=='__main__': unittest.main()
