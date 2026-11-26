function l(l,t=300){let e=null;const n=function(...n){e&&clearTimeout(e),e=setTimeout(()=>{l.apply(this,n),e=null},t)};return n.cancel=()=>{e&&(clearTimeout(e),e=null)},n}export{l as d};
