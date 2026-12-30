Add-Type -AssemblyName System.Speech;
$v=New-Object System.Speech.Synthesis.SpeechSynthesizer;
$v.SelectVoice('Microsoft Irina Desktop');
$a=New-Object System.Speech.AudioFormat.SpeechAudioFormatInfo(16000,[System.Speech.AudioFormat.AudioBitsPerSample]::Sixteen,[System.Speech.AudioFormat.AudioChannel]::Mono);
$dir=Join-Path $env:TEMP 'vasya-kws-synthetic';
New-Item -ItemType Directory -Path $dir -Force|Out-Null;
$i=0;
foreach($s in @('Вася','Вась','Василий','Васька','Васёк')){foreach($u in @("$s!","${s}?","$s.","Эй, $s!","Привет, $s!")){$v.SetOutputToWaveFile("$dir\$i.wav",$a);
$v.Speak($u);
$v.SetOutputToNull();
$i++};
$i++};
foreach($u in @('Ася','Ваня','Давай','Василиса','А вас?','Восемь','Ваза','Спасибо','Настя','Привет','Где Вася?','Кто там','Эй, Саша!','Пойдём гулять','Петя','Вася уже ушёл','Вас понял','Пять','Тише','Дай воды')){$v.SetOutputToWaveFile("$dir\$i.wav",$a);
$v.Speak($u);
$v.SetOutputToNull();
$i++};
$v.Dispose();
Write-Output $dir