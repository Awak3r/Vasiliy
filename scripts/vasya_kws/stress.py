"""Independent phrases, plus shifted/noisy repeats of existing test utterances."""
from pathlib import Path
import sys, struct, os, subprocess
import numpy as np
import torch

work=Path(sys.argv[1]); torch.set_num_threads(3); torch.manual_seed(456)
texts=['Вас нет дома','Где Василий','Пусть Вася придёт','Здесь живёт Вася','Это сделал Васёк','Не звони Васе','А Василий дома?','Васька спит','Вася пошёл гулять','Я видел Василия','Васильки','Квасик','Асенька','Васечка','Ваше имя','Давай сюда','У тебя всё хорошо?','Семь часов','Спокойной ночи','Сейчас скажу','Отличная идея','Осталось пять минут','Алиса','Салют','Маруся','Василиса, привет','Васильевич','Зови меня Ваня','Давай спать','Всё хорошо','Какая погода','Дай мне ответ','Скажи ещё раз','Один два три','Кошка на окне','Рад тебя видеть','Пора вставать','На связи','Меня зовут Саша','Я здесь']
rng=np.random.default_rng(945)
def evaluate(rows):
    buf=bytearray()
    for x in rows:
        x=np.pad(x,(3200,4800));buf.extend(struct.pack('<I',len(x)));buf.extend(np.clip(x,-32767,32767).astype('<i2').tobytes())
    a=subprocess.run([work/'check'],input=buf,capture_output=True,check=True)
    hits=np.array(list(map(int,a.stdout.split())))
    assert len(hits)==len(rows)
    return hits
m=torch.package.PackageImporter(os.path.expanduser('~/.cache/xiaozhi-voice/v5_6_ru.pt')).load_pickle('tts_models','model')
for voice in ['xenia','aidar','eugene']:
    rows=[]
    for s in texts:
        with torch.inference_mode():x=m.apply_tts(text=s,speaker=voice,sample_rate=24000).numpy()
        x=np.convolve(x,[.15,.7,.15],mode='same');x=np.interp(np.arange(0,len(x),1.5),np.arange(len(x)),x);rows.append(10000*x/np.max(abs(x)))
    hits=evaluate(rows);print(voice,len(rows),[texts[i] for i in np.flatnonzero(hits)],flush=True)
for noise in [0,45,95]:
    rows=[]
    for i in range(30):
        if i%6==5:continue
        x=np.load(work/'clips'/f'xenia-{i}.npy');x=x/np.max(abs(x))*8000
        for scale in [.92,1.,1.08]:
            v=np.interp(np.arange(0,len(x),scale),np.arange(len(x)),x);v=np.pad(v,(int(rng.integers(256)),3500));v+=rng.normal(0,noise,len(v));rows.append(v)
    hits=evaluate(rows);print('noise rms',noise,'hits',np.count_nonzero(hits),'of',len(rows))
