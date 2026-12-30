import os, sys, torch, numpy as np
from pathlib import Path
names = ['Вася','Вась','Василий','Васька','Васёк']
negative = 'Ася Ваня Витя Васян Валя Валерий Саша Паша Настя Саня Вова Василиса вас нас раз василёк восемь вот весь ваш вафля квас здесь спать свет сейчас привет погода включи приветствие сколько тише фас пять спас спасибо боюсь'.split()+['А у вас?','Как вас зовут?','Я вас слушаю','Эй, Ваня','Эй, Ася','Эй, Васян','Вас уже ждут','Вас нет','У вас есть время','Сегодня тепло','Ты здесь','Который час','Доброе утро','Я пойду гулять','Меня зовут Вася','Где Вася','Вася уже ушёл','Василий ушёл домой','Это Васька','Ася, ты тут','Эй, слушай','Сейчас посмотрю','Давай играть','Как дела','Василий Петрович','Сколько времени','Ничего не слышно','Нет','Да','Какой сегодня день']
if __name__=='__main__':
 torch.set_num_threads(3);torch.manual_seed(321);out=Path(sys.argv[1]);out.mkdir(exist_ok=True)
 m=torch.package.PackageImporter(os.path.expanduser('~/.cache/xiaozhi-voice/v5_6_ru.pt')).load_pickle('tts_models','model')
 for voice in ['aidar','baya','kseniya','eugene','xenia']:
  for i,s in enumerate([a+b+c for b in names for a,c in [('', '!'),('', '?'),('','.'),('Эй, ','!'),('Привет, ','!'),('',', ты здесь?')]]+negative):
   f=out/f'{voice}-{i}.npy'
   if f.exists():continue
   with torch.inference_mode():x=m.apply_tts(text=s,speaker=voice,sample_rate=24000).numpy()
   x=np.convolve(x,[.15,.7,.15],mode='same');x=np.interp(np.arange(0,len(x),1.5),np.arange(len(x)),x);np.save(f,x.astype('float32'))
  print(voice,i+1,flush=True)
