import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

sys.path.insert(0,str(Path(__file__).resolve().parents[1]))
import vasiliy_deploy_infinix as w


def elf(text):
 return b"\x7fELF\x02\x01\x01" + b"\0"*9 + b"\x03\0\xb7\0" + b"\0"*44 + text


class Site:
 def __init__(self, path):
  self.root=path; self.panel=path/'panel'; self.panel.mkdir()
  self.window=self.panel/'ota-window.env'
  self.targets={w.VOICE:path/'current/voice','vasiliy-fx-gate':path/'fx/fxvoice'}
  for role,p in self.targets.items():
   p.parent.mkdir(); p.write_bytes(elf(role.encode())); p.chmod(0o700)
  self.old={r:p.read_bytes() for r,p in self.targets.items()}
  self.pids={r:i for i,r in enumerate((w.VOICE, *w.SIBLINGS),1)}
  self.health_fail=False; self.calls=[]
 def pid(self,role): return self.pids[role]
 def binary(self,pid,path): return path.read_bytes()
 def restart_role(self,role): self.calls.append(role); self.pids[role]+=20
 def voice_env(self,pid): return {}
 def ota_status(self):
  if self.targets[w.VOICE].read_bytes()==self.old[w.VOICE]: return None
  return {'phase':'inactive','voice_active':False,'intercom_state':'empty'}
 def status(self,role,key): return {'connected':False} if role=='board' else {'state':'empty'}
 def health(self):
  if self.health_fail and self.targets[w.VOICE].read_bytes()!=self.old[w.VOICE]:
   raise w.Refuse('candidate failed')

class BackendTests(unittest.TestCase):
 def test_backend_pair_rolls_back_after_failed_verification(self):
  with tempfile.TemporaryDirectory() as d:
   site=Site(Path(d)); site.health_fail=True
   roles=tuple(site.targets); next_pair=[elf(b'new voice'),elf(b'new gate')]
   with self.assertRaisesRegex(w.Refuse,'candidate failed'):
    w.deploy_backend(site,tuple(w.sha(site.old[r]) for r in roles),tuple(map(w.sha,next_pair)),next_pair)
   self.assertEqual([site.targets[r].read_bytes() for r in roles],[site.old[r] for r in roles])
   self.assertEqual(site.calls,[*roles,*reversed(roles)])
   self.assertEqual(site.pid('vasiliy-robot'),2)

 def test_backend_pair_updates_only_the_two_pinned_binaries(self):
  with tempfile.TemporaryDirectory() as d:
   site=Site(Path(d)); roles=tuple(site.targets); next_pair=[elf(b'new voice'),elf(b'new gate')]
   w.deploy_backend(site,tuple(w.sha(site.old[r]) for r in roles),tuple(map(w.sha,next_pair)),next_pair)
   self.assertEqual(site.calls,list(roles))
   self.assertEqual([site.targets[r].read_bytes() for r in roles],next_pair)
   self.assertEqual({p.read_bytes() for p in (site.panel/'backend-rollback').glob('*/*')},set(site.old.values()))

 def test_cli_rejects_candidate_digest_before_ssh(self):
  with tempfile.TemporaryDirectory() as d:
   one = Path(d)/"voice"; one.write_bytes(elf(b"one"))
   two = Path(d)/"gate"; two.write_bytes(elf(b"two"))
   cmd=[sys.executable,str(Path(__file__).resolve().parents[1]/"vasiliy-deploy.py"),"backend",str(one),str(two),
        "--current-voice-sha256","1"*64,"--current-gate-sha256","2"*64,
        "--approve-voice-sha256","3"*64,"--approve-gate-sha256",w.sha(two.read_bytes()),"--confirm-quiet"]
   p=subprocess.run(cmd,capture_output=True,text=True,timeout=5)
   self.assertEqual(p.returncode,1,p.stderr)
   self.assertIn("do not match approved SHA-256",p.stderr)

 def test_no_backend_switch_during_active_ota(self):
  with tempfile.TemporaryDirectory() as d:
   site=Site(Path(d)); roles=tuple(site.targets); next_pair=[elf(b"new voice"),elf(b"new gate")]
   site.voice_env=lambda _: {"VOICE_OTA_SHA256":"1"*64}
   site.ota_status=lambda: {"phase":"offered","voice_active":False,"intercom_state":"empty"}
   with self.assertRaises(w.Refuse):
    w.deploy_backend(site,tuple(w.sha(site.old[r]) for r in roles),tuple(map(w.sha,next_pair)),next_pair)
   self.assertEqual(site.calls,[])

 def test_gate_only_after_confirmed_ota_does_not_restart_voice(self):
  with tempfile.TemporaryDirectory() as d:
   site=Site(Path(d)); roles=tuple(site.targets); next_pair=[site.old[w.VOICE],elf(b"new gate")]
   site.voice_env=lambda _: {"VOICE_OTA_SHA256":"1"*64}
   site.ota_status=lambda: {"phase":"boot_confirmed","voice_active":False,"intercom_state":"empty"}
   old_voice=site.pid(w.VOICE)
   w.deploy_backend(site,tuple(w.sha(site.old[r]) for r in roles),tuple(map(w.sha,next_pair)),next_pair)
   self.assertEqual(site.calls,["vasiliy-fx-gate"])
   self.assertEqual(site.pid(w.VOICE),old_voice)
   self.assertEqual(site.targets["vasiliy-fx-gate"].read_bytes(),next_pair[1])


 def test_voice_switch_only_after_proven_closed_and_expired_ota(self):
  for scenario in ('confirmed', 'future', 'mismatch', 'no-exact-log', 'offered'):
   with self.subTest(scenario=scenario), tempfile.TemporaryDirectory() as d:
    site=Site(Path(d)); site.ota=site.root/'ota'; site.ota.mkdir()
    raw=bytearray(8192); raw[0]=0xe9; raw[12:14]=b'\x09\x00'; raw[32:36]=b'\x32\x54\xcd\xab'
    raw[48:54]=b'2.6.32'; raw[80:88]=b'xiaozhi\x00'; raw[176:208]=bytes(range(32)); raw[220:236]=b'quandong-s3-dev\x00'
    image=w.describe(bytes(raw)); archive=site.ota/image.digest; archive.write_bytes(raw); archive.chmod(0o600)
    until=w.utc(w.now()+w.dt.timedelta(minutes=1) if scenario=='future' else w.now()-w.dt.timedelta(minutes=1))
    env={'VOICE_OTA_IMAGE':str(archive),'VOICE_OTA_SHA256':image.digest,'VOICE_OTA_FROM':'2.6.31','VOICE_OTA_UNTIL':until}
    status={'phase':'offered' if scenario=='offered' else 'boot_confirmed','from':'2.6.31','to':'2.6.33' if scenario=='mismatch' else image.version,'deadline':until,'voice_active':False,'intercom_state':'empty'}
    site.voice_env=lambda _: env if site.pid(w.VOICE)==1 else {}
    site.ota_status=lambda: status if site.pid(w.VOICE)==1 else {'phase':'inactive','voice_active':False,'intercom_state':'empty'}
    site.verify_base=lambda pid, base, loaded, live: 'legacy marker' if scenario=='no-exact-log' else 'exact authenticated version/ELF log'
    site.idle=lambda expected: self.assertEqual(expected,image.version)
    old=[site.old[r] for r in site.targets]; cand=[elf(b'new voice'),old[1]]
    run=lambda: w.deploy_backend(site,tuple(map(w.sha,old)),tuple(map(w.sha,cand)),cand)
    if scenario=='confirmed':
     run(); self.assertEqual(site.calls,[w.VOICE])
    else:
     with self.assertRaises(w.Refuse): run()
     self.assertEqual(site.calls,[])


 def test_status_distinguishes_stale_board_and_unavailable_gate(self):
  with tempfile.TemporaryDirectory() as d:
   site=Site(Path(d)); t=w.now().replace(microsecond=0)
   site.status=lambda role, key: ({'firmware':'2.6.32','connected':False,'last_seen':w.utc(t-w.dt.timedelta(minutes=3))} if role=='board' else {'state':'empty'})
   site.ota_status=lambda: {'phase':'inactive','voice_active':False,'intercom_state':'empty','trigger_attempts':0,'trigger_acks':0}
   def probe(url, **kw):
    if url.startswith(w.GATE): raise w.Refuse('gate unavailable')
    return b'ok\n' if url.endswith('/healthz') else b''
   site.probe=probe
   result=w.maintenance_snapshot(site)
   self.assertEqual(result['board']['state'],'stale')
   self.assertEqual(result['checks'],{'bridge':True,'gate':False,'public_voice':True})
   self.assertEqual(result['ota']['phase'],'inactive')
   self.assertEqual(result['binaries'],{r:w.sha(x) for r,x in site.old.items()})
   self.assertEqual(site.calls,[])
