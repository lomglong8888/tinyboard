// Convert GFM into compact paragraphs and styled runs. Never execute message HTML.
const md = new marked.Marked({gfm:true,extensions:[
 {name:'equation',level:'block',start(s){return s.indexOf('$$')},
  tokenizer(s){let m=/^ *\$\$([\s\S]+?)\$\$[ \t]*(?:\n|$)/.exec(s);if(m)return {type:'equation',raw:m[0],text:m[1].trim()}}},
 {name:'formula',level:'inline',start(s){return s.indexOf('$')},
  tokenizer(s){let m=/^\$\$([\s\S]+?)\$\$|^\$(?![\s$])((?:\\.|[^$\\\n])+?)\$(?!\d)/.exec(s);if(m)return {type:'formula',raw:m[0],text:m[1]||m[2]}}}
]});
function math(tex,display){
 if(tex.length>1800)return null;
 try{
  const root=katex.__renderToDomTree(tex,{output:'mathml',trust:false,displayMode:display,maxExpand:250,maxSize:8,strict:'ignore'}).children[0].children[0].children[0];
  let count=0;
  function pack(n,d=0){
   if(++count>1600||d>32)throw Error();
   if(n.text!=null)return String(n.text);
   if(n.type==='mspace'||n.width!=null)return ' ';
   return [n.type,...(n.children||[]).map(x=>pack(x,d+1))];
  }
  return pack(root);
 }catch(e){return null}
}
function read(source){
 const out=[];
 function inline(ts,style=0){
  const runs=[];
  for(const t of ts||[]){
   if(t.type==='formula'||t.type==='equation')runs.push([t.text,style,math(t.text,t.type==='equation')]);
   else if(t.type==='br')runs.push(['\n',style]);
   else if(t.type==='html')continue;
   else if(t.tokens)runs.push(...inline(t.tokens,style|({strong:1,em:2,codespan:4,del:8,link:16}[t.type]||0)));
   else if(t.text)runs.push([t.text,style|(t.type==='codespan'?4:0)]);
  }
  return runs;
 }
 function blocks(ts,quote=false){
  for(let t of ts){
   switch(t.type){
   case 'space':case 'html':break;
   case 'blockquote':blocks(t.tokens,true);break;
   case 'list':t.items.forEach((item,i)=>{
    let at=out.length;blocks(item.tokens,quote);
    if(out[at])out[at][1].unshift([item.task?(item.checked?'☑ ':'☐ '):t.ordered?(t.start+i)+'. ':'• ',16])
   });break;
   case 'table':out.push(['table',[t.header,...t.rows].map(row=>row.map(cell=>inline(cell.tokens)))]);break;
   case 'hr':out.push(['line',[]]);break;
   case 'code':out.push(['code',[[t.text,4]]]);break;
   case 'equation':out.push(['math',inline([t])]);break;
   default:out.push([t.type==='heading'?'h'+t.depth:quote?'quote':'p',inline(t.tokens||[t])]);
   }
  }
 }
 blocks(md.lexer(source));
 return JSON.stringify(out);
}
