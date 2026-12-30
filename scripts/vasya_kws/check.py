from pathlib import Path
import sys,struct,subprocess,numpy as np
work=Path(sys.argv[1]);buf=bytearray();cases=[]
def push(x,g,i):
    x=np.pad(x,(3200,4800));buf.extend(struct.pack('<I',len(x)));buf.extend(np.clip(x,-32767,32767).astype('<i2').tobytes());cases.append((g,i))
for f in sorted((work/'clips').glob('*.npy')):
    voice,i=f.stem.split('-');i=int(i);x=np.load(f);x=x/max(abs(x))
    if i<30 and i%6==5:continue
    push(x*10000,voice,i)
for f in sorted((work/'irina').glob('*.raw')):
    push(np.fromfile(f,'<i2'),'irina',int(f.stem))
rng=np.random.default_rng(42)
for i in range(50):
    x=rng.normal(size=8800)*800 if i%2 else np.sin(np.arange(8800)*i*.03)*4000
    push(x,'noise',30+i)
z=subprocess.run([work/'check'],input=buf,capture_output=True,check=True);hits=list(map(int,z.stdout.split()));assert len(cases)==len(hits)
for v in sorted(set(k for k,i in cases)):
    r=[(i,h) for (k,i),h in zip(cases,hits) if k==v];print(v,'hits', [sum(h>0 for i,h in r if i//6==j) for j in range(5)],'missed',[i for i,h in r if i<30 and not h], 'false',[i for i,h in r if i>=30 and h], 'negative',sum(i>=30 for i,h in r))
