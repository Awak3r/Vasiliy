"""Deterministic room simulation: low-level sounds adjacent to an isolated name."""
from pathlib import Path
import sys,struct,subprocess
import numpy as np
work=Path(sys.argv[1])
for mode in ('clean','edges','echo'):
    rng=np.random.default_rng(433);buf=bytearray();groups=[]
    for f in sorted((work/'clips').glob('*.npy')):
        voice,i=f.stem.split('-');i=int(i)
        if i<30 and i%6==5:continue
        x=np.load(f);x=x/np.max(abs(x));x=x[np.flatnonzero(abs(x)>.02)[0]:np.flatnonzero(abs(x)>.02)[-1]+1]
        for amp in (1700,3500):
            v=np.pad(x*amp,(44000,16000));v+=rng.normal(0,21,len(v))
            if mode=='edges':
                for off in [42000,44000+len(x)+1600]:v[off:off+560]+=rng.normal(0,68,560)
            if mode=='echo':
                for off,a in [(430,.36),(812,-.21),(1660,.13)]:v[off:]+=v[:-off].copy()*a
            buf.extend(struct.pack('<I',len(v)));buf.extend(np.clip(v,-32767,32767).astype('<i2').tobytes());groups.append('negative' if i>=30 else 'held' if voice=='xenia' else 'known')
    hits=list(map(int,subprocess.run([work/'check'],input=buf,capture_output=True,check=True).stdout.split()))
    assert len(hits)==len(groups)
    results={g:(sum(h for h,k in zip(hits,groups) if k==g),groups.count(g)) for g in sorted(set(groups))}
    print(mode,results,flush=True)
    assert results['negative'][0] <= 2
    if mode=='edges':assert results['held'][0]>=30
