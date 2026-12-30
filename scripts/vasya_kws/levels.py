"""Run the actual C++ detector on synthetic names at different microphone levels."""
from pathlib import Path
import sys,struct,subprocess
import numpy as np
work=Path(sys.argv[1])
for voice in sys.argv[2:] or ['irina']:
    rng=np.random.default_rng(433)
    files=sorted((work/'irina').glob('*.raw') if voice=='irina' else (work/'clips').glob(voice+'-*.npy'))
    signals=[]
    for f in files:
        i=int(f.stem.split('-')[-1]);x=np.fromfile(f,'<i2').astype(float) if voice=='irina' else np.load(f)
        if i<30 and i%6==5:continue
        signals.append((i,x/np.max(abs(x))))
    assert sum(i<30 for i,x in signals)==25
    for level,dc,noise in [(10000,0,0),(520,0,3),(10500,1400,12),(23000,0,580),(7800,0,95)]:
        buf=bytearray()
        for i,x in signals:
            y=np.pad(x*level,(41600,14400));y+=dc+rng.normal(0,noise,len(y))
            buf.extend(struct.pack('<I',len(y)));buf.extend(np.clip(y,-32767,32767).astype('<i2').tobytes())
        hits=list(map(int,subprocess.run([work/'check'],input=buf,capture_output=True,check=True).stdout.split()))
        assert len(hits)==len(signals)
        ok=sum(h==1 for (i,_),h in zip(signals,hits) if i<30)
        fp=sum(h for (i,_),h in zip(signals,hits) if i>=30)
        print(voice,level,dc,noise,ok,fp,flush=True)
        if level==520 or dc: assert ok>=15 and fp<=3
