from pathlib import Path
import sys, struct, os, subprocess
import numpy as np


work=Path(sys.argv[1])
rng=np.random.default_rng(945)
def evaluate(rows):
    buf=bytearray()
    for x in rows:
        x=np.pad(x,(3200,4800));buf.extend(struct.pack('<I',len(x)));buf.extend(np.clip(x,-32767,32767).astype('<i2').tobytes())
    a=subprocess.run([work/'check'],input=buf,capture_output=True,check=True)
    hits=np.array(list(map(int,a.stdout.split())))
    assert len(hits)==len(rows)
    return hits
for noise in [0,45,95,160]:
    rows=[]
    for i in range(30):
        if i%6==5:continue
        x=np.load(work/'clips'/f'xenia-{i}.npy');x=x/np.max(abs(x))*8000
        for scale in [.92,1.,1.08]:
            v=np.interp(np.arange(0,len(x),scale),np.arange(len(x)),x);v=np.pad(v,(36000+int(rng.integers(256)),3500));v+=rng.normal(0,noise,len(v));rows.append(v)
    hits=evaluate(rows);print('noise rms',noise,'hits',np.count_nonzero(hits),'of',len(rows))
