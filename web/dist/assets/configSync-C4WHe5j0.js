const t=new Set;function o(n){for(const e of Array.from(t))try{e(n)}catch{}}function r(n){return t.add(n),()=>{t.delete(n)}}export{o as n,r as o};
