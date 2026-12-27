// Run with Node 22+ from this directory.
const fs=require('node:fs'),vm=require('node:vm'),assert=require('node:assert/strict');
const env=vm.createContext({});
for(const f of ['marked.umd.js','katex.min.js','read.js'])
 vm.runInContext(fs.readFileSync('assets/'+f,'utf8'),env);
const parse=s=>JSON.parse(env.read(s));
const doc=parse('# TinyBoard\n\n**标题** 和 $x^2$\n\n$$\n\\frac{1}{2}\n$$\n\n|A|B|\n|-|-|\n|1|2|\n\n```js\n$x$\n```');
assert.deepEqual(doc.map(b=>b[0]),['h1','p','math','table','code']);
assert.equal(doc[1][1][0][1],1);
assert.match(JSON.stringify(doc[1]),/msup/);
assert.match(JSON.stringify(doc[2]),/mfrac/);
assert.equal(doc[4][1][0][0],'$x$');
assert.equal(parse('$\\badcommand$')[0][1][0][2],null);
assert.equal(parse('<script>alert(1)</script>').length,0);
console.log('TinyBoard parser tests passed');
