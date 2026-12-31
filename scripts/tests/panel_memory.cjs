const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');
const html = fs.readFileSync(process.argv[2] || 'prototypes/vasiliy-panel.html', 'utf8');
const script = html.match(/<script>([\s\S]*?)<\/script>/)[1];
const fixture = process.argv[3] === '-' ? JSON.parse(fs.readFileSync(0,'utf8')) : {
 '/api/panel/memory-status': {available:true,enabled:true,count:1},
 '/api/panel/memory-records': {available:true,enabled:true,records:[{key:'hobby:шахматы', text:'я люблю шахматы', updated:1798675687000000000}]}
};
class Element {
 children=[]; textContent=''; classList={toggle(){}};
 addEventListener() {}
 append(...items) {this.children.push(...items)}
 replaceChildren(...items) {this.children=items}
}
const nodes = Object.fromEntries([...html.matchAll(/\bid="([^"]+)"/g)].map(([,id])=>[id,new Element()]));
nodes.question.value='';
const context=vm.createContext({document:{getElementById:id=>nodes[id],querySelectorAll:()=>[],createElement:()=>new Element()},matchMedia:()=>({matches:false}),setInterval(){},fetch:async path=>({ok:!!fixture[path],json:async()=>fixture[path]})});
(async()=>{
 vm.runInContext(script,context);
 await nodes['refresh-memory'].onclick();
 const {enabled,records}=fixture['/api/panel/memory-records'];
 assert.equal(nodes['memory-enabled'].textContent,enabled?'Включена':'Выключена');
 assert.equal(nodes['memory-count'].textContent,String(records.length));
 assert.deepEqual(nodes['memory-records'].children.map(el=>el.textContent),records.map(r=>r.text));
 console.log('PASS: memory tab renders exact saved text');
})().catch(err=>{console.error(err.message);process.exitCode=1;});
