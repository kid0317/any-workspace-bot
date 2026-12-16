import http.client
import importlib.util
import json
from pathlib import Path
import unittest
from urllib.parse import urlsplit

spec=importlib.util.spec_from_file_location('timeout_relay',Path(__file__).parent/'antigravity/auth_proxy.py')
relay_module=importlib.util.module_from_spec(spec);spec.loader.exec_module(relay_module)


class RelayTimeoutTests(unittest.TestCase):
    def test_default_and_configured_timeout_reach_upstream_connection(self):
        captured=[]
        class Connection:
            def __init__(self,host,timeout):captured.append(timeout)
            def request(self,*args,**kwargs):raise TimeoutError('fixture timeout')
            def close(self):pass
        for options,want in [({},18000),({'request_timeout':.025},.025)]:
            relay=relay_module.PinnedRelay('https://fixture.fcapp.run','fixture-model','synthetic-key',connection_factory=Connection,**options)
            relay.start()
            try:
                url=urlsplit(relay.base_url)
                client=http.client.HTTPConnection(url.hostname,url.port,timeout=2)
                client.request('POST','/v1/chat/completions',body=json.dumps({'model':'fixture-model'}),headers={'Content-Type':'application/json'})
                response=client.getresponse();self.assertEqual(response.status,502);response.read();client.close()
                self.assertEqual(captured[-1],want)
            finally:relay.close()


if __name__=='__main__':unittest.main()
