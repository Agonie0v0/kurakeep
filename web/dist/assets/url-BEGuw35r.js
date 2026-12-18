function e(r){if(typeof r!="string")return;const o=r.trim();if(o)try{const t=new URL(o);return t.protocol==="http:"||t.protocol==="https:"?t.href:void 0}catch{return}}export{e as s};
