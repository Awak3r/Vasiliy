#!/usr/bin/env python3
"""Groq text latency probe. Fixed invented questions only; no robot state."""
import argparse
import getpass
import http.client
import json
import math
import os
import re
import ssl
import time

FIXTURES = (
    "Почему снег хрустит под ногами?", "Почему небо голубое?", "Почему лёд тает?",
    "Почему ветер шумит?", "Почему птицы поют?", "Почему радуга разноцветная?",
    "Почему корабль держится на воде?", "Зачем велосипеду передачи?",
    "Чем пар отличается от дыма?", "Почему чай остывает быстрее без крышки?",
    "Почему после грозы пахнет иначе?", "Зачем каска строителю?",
)
SENTENCE = re.compile(r"[.!?…](?:\s|$)")
FILLER = re.compile(r"^(?:да|нет|интересный вопрос|отличный вопрос|хороший вопрос|давай разбер[её]мся)[.!?…]*$", re.I)


def first_answer(lines, clock):
    seen_text = first_sentence = None
    acc = ""
    done = False
    for raw in lines:
        raw = raw.strip()
        if not raw.startswith(b"data: "):
            continue
        payload = raw[6:]
        if payload == b"[DONE]":
            done = True
            break
        obj = json.loads(payload)
        if "error" in obj:
            raise ValueError("provider stream error")
        for choice in obj.get("choices", []):
            d = choice.get("delta", {}).get("content")
            if not isinstance(d, str) or not d.strip():
                continue
            if seen_text is None:
                seen_text = clock()
            acc += d
            if first_sentence is None:
                start = 0
                for m in SENTENCE.finditer(acc):
                    s = acc[start:m.end()].strip()
                    start = m.end()
                    if len(s.split()) >= 4 and not FILLER.fullmatch(s):
                        first_sentence = clock()
                        break
    if not done or seen_text is None or first_sentence is None or not re.search('[а-яё]', acc.lower()):
        raise ValueError("no complete Russian first sentence")
    return seen_text, first_sentence, acc.strip()


def run(key, idle, model, effort):
    client = http.client.HTTPSConnection('api.groq.com', timeout=12, context=ssl.create_default_context())
    headers = {'Authorization': 'Bearer ' + key, 'Content-Type': 'application/json'}
    rows = []
    try:
        for i, question in enumerate(FIXTURES):
            if idle and i == len(FIXTURES) // 2:
                client.close()
                time.sleep(idle)
            body = json.dumps({'model':model,'reasoning_effort':effort,'stream':True,
                'max_completion_tokens':256, 'messages':[
                    {'role':'system','content':'Ответь разговорным русским. Сначала короткий ответ по сути, при необходимости ещё одно предложение. Без разметки.'},
                    {'role':'user','content':question},
                ]}).encode()
            start = time.clock_gettime_ns(time.CLOCK_BOOTTIME)
            now = lambda: (time.clock_gettime_ns(time.CLOCK_BOOTTIME)-start)//1_000_000
            client.request('POST','/openai/v1/chat/completions',body,headers)
            resp = client.getresponse()
            if resp.status != 200:
                raise SystemExit(f'API HTTP {resp.status}; no speed result for this request')
            delta, phrase, reply = first_answer(resp, now)
            resp.read()
            rows.append(phrase)
            print(f'{i+1:02d} text={delta}ms phrase={phrase}ms | {reply}', flush=True)
    finally:
        client.close()
    n = len(rows)
    print(f'phrase_p90_ms={sorted(rows)[math.ceil(.9*n)-1]} below_850ms={sum(t<850 for t in rows)}/{n}; manually check answer quality')


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument('--idle', type=int, default=30, choices=range(0, 121), metavar='SECONDS')
    p.add_argument('--self-test', action='store_true')
    p.add_argument("--model", choices=("qwen/qwen3.8-27b", "openai/gpt-oss-20b"), default="qwen/qwen3.8-27b")
    a = p.parse_args()
    if a.self_test:
        def line(delta):
            return b'data: ' + json.dumps({'choices':[{'delta':delta}]}).encode()
        lines = [line({'reasoning':'не выводить'}),line({'role':'assistant'}),
                 line({'content':'Хороший вопрос. '}),line({'content':'Свет рассеивается в атмосфере.'}),b'data: [DONE]']
        assert first_answer(lines, iter((10,20)).__next__) == (10,20,'Хороший вопрос. Свет рассеивается в атмосфере.')
        for bad in (lines[:-1], [lines[0],lines[-1]]):
            try:
                first_answer(bad,lambda:0)
            except ValueError:
                continue
            raise AssertionError('counted an incomplete answer')
        print('self-test passed')
        return
    key=os.environ.get('GROQ_API_KEY','').strip() or getpass.getpass('Groq API key (hidden): ').strip()
    if not key:
        raise SystemExit('No Groq API key; provider inference was not measured.')
    run(key, a.idle, a.model, 'none' if a.model.startswith('qwen/') else 'low')


if __name__ == '__main__':
    main()
