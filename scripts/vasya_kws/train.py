"""Synthetic only. Last Silero speaker is excluded from fitting."""
import sys
from pathlib import Path
import numpy as np
import torch
from torch import nn

work=Path(sys.argv[1]); torch.set_num_threads(4);torch.manual_seed(65)
rng=np.random.default_rng(763)
edges=np.rint(np.geomspace(5,130,25)-3).astype(int);edges=np.maximum.accumulate(edges-np.arange(25))+np.arange(25)
window=np.hanning(256)

def sample(x,aug):
    x=x/(np.max(abs(x))+1e-8)
    if aug:
        x=np.interp(np.arange(0,len(x),rng.uniform(.79,1.23)),np.arange(len(x)),x)
        off=int(rng.integers(32,950));x[off:]+=rng.uniform(-.35,.35)*x[:-off].copy()
        x[1:]+=rng.uniform(-.75,.65)*x[:-1].copy()
        x+=rng.normal(0,10**rng.uniform(-4,-2.35),len(x))
    x=np.pad(x,(int(rng.integers(256)),512));x=x[:len(x)//256*256].reshape(-1,256)
    rms=np.sqrt((x*x).mean(1));ids=np.flatnonzero(rms>max(.019,rms.max()*.055))
    a,b=ids[0],ids[-1];a=max(0,a+int(rng.integers(-1,2)));b=min(len(x)-1,b+int(rng.integers(-1,2)))
    p=abs(np.fft.rfft(x[a:b+1]*window))**2
    f=np.log(np.add.reduceat(p,edges,axis=1)[:,:24]+.00001)
    if aug:f+=rng.normal(0,.35,24)
    f=np.maximum(f,f.max()-14);f=(f-f.mean(1,keepdims=True))*.25
    return f[np.rint(np.linspace(0,len(f)-1,32)).astype(int)]

def data(hold,repeat):
    X=[];Y=[]
    paths=sorted((work/'clips').glob('*.npy'))
    paths.extend(sorted((work/'irina').glob('*.raw')))
    for path in paths:
        voice,i=path.stem.split('-') if path.suffix=='.npy' else ('irina',path.stem);i=int(i)
        if (voice=='xenia')!=hold or (i<30 and i%6==5):continue
        x=np.load(path) if path.suffix=='.npy' else np.fromfile(path,'<i2').astype(float)
        for j in range(repeat):
            X.append(sample(x,j>0));Y.append(i//6+1 if i<30 else 0)
    return torch.tensor(np.array(X),dtype=torch.float32).transpose(1,2),torch.tensor(Y)

net=nn.Sequential(nn.Conv1d(24,24,3),nn.ReLU(),nn.MaxPool1d(2),nn.Conv1d(24,24,3),nn.ReLU(),nn.MaxPool1d(2),nn.Flatten(),nn.Dropout(.23),nn.Linear(144,6))
x,y=data(False,32);print(x.shape,edges,flush=True)
opt=torch.optim.AdamW(net.parameters(),lr=.003)
for epoch in range(40):
    for b in torch.randperm(len(x)).split(128):
        loss=nn.functional.cross_entropy(net(x[b]),y[b]);opt.zero_grad();loss.backward();opt.step()
net.eval();x,y=data(True,4);prob=net(x).softmax(1).detach().numpy();print('synthetic holdout',[(i,(prob[y.numpy()==i,0]<.05).sum(),int((y==i).sum())) for i in range(6)])
with (work/'weights.h').open('w') as f:
    print('#pragma once\nnamespace vasya_weights {',file=f)
    for name,p in [('edges',edges),('window',window),('cosine',np.cos(2*np.pi*np.arange(128)/256)),('sine',-np.sin(2*np.pi*np.arange(128)/256))]+list(zip(('w1','b1','w2','b2','w3','b3'),[p.detach().numpy() for p in net.parameters()])):
        print('inline constexpr', 'int' if name=='edges' else 'float', name+'[] = {',file=f)
        for i in range(0,p.size,8):print(','.join(str(int(v)) if name=='edges' else ('%.8ef'%v) for v in p.flatten()[i:i+8])+',',file=f)
        print('};',file=f)
    print('}',file=f)
