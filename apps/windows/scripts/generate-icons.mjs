import {readFileSync,writeFileSync,mkdirSync} from 'node:fs';
import {fileURLToPath} from 'node:url';
import {deflateSync} from 'node:zlib';
const source=readFileSync(new URL('../../../web/public/monitor.svg',import.meta.url),'utf8');
if(!source.includes('d="M5 16h5l4-9 5 18 3-9h5"')||!source.includes('fill="#23695b"')||!source.includes('stroke="#fffefa"')||!source.includes('stroke-width="2.3"'))throw Error('Services source artwork changed: update and verify the rasterizer.');
const root=new URL('../Services.App/Assets/',import.meta.url);
const sizes=[16,24,32,48,64,128,256];
const points=[[5,16],[10,16],[14,7],[19,25],[22,16],[27,16]];
function distance(x,y,a,b){const dx=b[0]-a[0],dy=b[1]-a[1],t=Math.max(0,Math.min(1,((x-a[0])*dx+(y-a[1])*dy)/(dx*dx+dy*dy)));return Math.hypot(x-a[0]-t*dx,y-a[1]-t*dy);}
function crc32(data){let c=0xffffffff;for(const v of data){c^=v;for(let i=0;i<8;i++)c=(c>>>1)^((c&1)?0xedb88320:0);}return (c^0xffffffff)>>>0;}
function chunk(name,data){const out=Buffer.alloc(data.length+12);out.writeUInt32BE(data.length);out.write(name,4);data.copy(out,8);out.writeUInt32BE(crc32(out.subarray(4,-4)),out.length-4);return out;}
function png(size){const raw=Buffer.alloc(size*(1+4*size));for(let y=0;y<size;y++)for(let x=0;x<size;x++){let ink=0,alpha=0;for(let sy=0;sy<4;sy++)for(let sx=0;sx<4;sx++){const px=(x+(sx+.5)/4)*32/size,py=(y+(sy+.5)/4)*32/size;const cx=Math.max(8,Math.min(24,px)),cy=Math.max(8,Math.min(24,py));if(Math.hypot(px-cx,py-cy)<=8){alpha++;if(points.slice(1).some((p,i)=>distance(px,py,points[i],p)<=1.15))ink++;}}const at=y*(1+4*size)+1+4*x;const mix=alpha?ink/alpha:0;for(let c=0;c<3;c++)raw[at+c]=Math.round([35,105,91][c]*(1-mix)+[255,254,250][c]*mix);raw[at+3]=Math.round(alpha/16*255);}const header=Buffer.alloc(13);header.writeUInt32BE(size);header.writeUInt32BE(size,4);header[8]=8;header[9]=6;return Buffer.concat([Buffer.from([137,80,78,71,13,10,26,10]),chunk('IHDR',header),chunk('IDAT',deflateSync(raw,{level:9})),chunk('IEND',Buffer.alloc(0))]);}
const images=sizes.map(png),directory=Buffer.alloc(6+16*sizes.length);directory.writeUInt16LE(1,2);directory.writeUInt16LE(sizes.length,4);let position=directory.length;for(let i=0;i<sizes.length;i++){const at=6+16*i;directory[at]=directory[at+1]=sizes[i]%256;directory.writeUInt16LE(1,at+4);directory.writeUInt16LE(32,at+6);directory.writeUInt32LE(images[i].length,at+8);directory.writeUInt32LE(position,at+12);position+=images[i].length;}
mkdirSync(root,{recursive:true});writeFileSync(new URL('Services.ico',root),Buffer.concat([directory,...images]));writeFileSync(new URL('Services.png',root),images.at(-1));
console.log('Generated Services pulse icon from web/public/monitor.svg:',fileURLToPath(root));
