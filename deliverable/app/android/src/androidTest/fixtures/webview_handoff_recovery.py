#!/usr/bin/env python3
"""Synthetic-only one-file WebView transport contrasts. No upstream connections."""
import argparse,io,json,re,ssl,threading,zipfile
from collections import Counter,deque
from datetime import datetime
from http.server import BaseHTTPRequestHandler,ThreadingHTTPServer
from pathlib import Path
from urllib.parse import parse_qs,urlsplit
HOST='accountscenter.instagram.com';NAME='Alice Instagram Fixture'
TLS=Path('/private/tmp/mux-provider-unified-tls');OPERATOR='local-controlled-probe'
MODES={'direct','window-open','anchor-blank','about-blank','rejected-recover'}
LOCK=threading.RLock();STATE={'mode':'direct'};COUNTS=Counter();META=deque(maxlen=128)
def reset(mode):
 with LOCK:STATE['mode']=mode;COUNTS.clear();META.clear()
b=io.BytesIO()
with zipfile.ZipFile(b,'w',zipfile.ZIP_DEFLATED) as z:
 z.writestr('followers_1.json',json.dumps([{'string_list_data':[{'href':'https://www.instagram.com/person_1_fixture','value':'person_1_fixture','timestamp':1704067201}]}]))
ZIP=b.getvalue()
def page():
 with LOCK:mode=STATE['mode']
 control='<a id="single-file-download" href="/fixture-parts/part-1.zip" target="_blank" onclick="singleDownload(event)">Download</a>' if mode=='anchor-blank' else '<button id="single-file-download" onclick="singleDownload(event)">Download</button>'
 return '''<!doctype html><html><head><meta name="viewport" content="width=device-width,initial-scale=1"></head><body style="font:14px sans-serif;margin:8px"><main>
<style>p{margin:4px 0}h1,h2{font-size:18px;margin:6px 0}#ready{position:relative;padding-top:34px}#download-archive{position:absolute;top:8px;right:8px}#single-files{position:fixed;left:10px;right:10px;bottom:8px;z-index:5;background:white;color:#111;border:2px solid #555;padding:10px}button,a{padding:7px 12px}ul{margin:4px;padding:8px}</style>
<section id="ready"><h1>Export your information</h1><h2>Available downloads</h2><ul><li><p>'''+NAME+''' (Instagram)</p><p>Available information</p><p>Export to Device · Once · JSON</p><p>Requested on '''+datetime.now().strftime('%-m/%-d/%y')+'''</p><button id="download-archive" onclick="showSingleFiles()">Download</button></li></ul></section>
<section id="single-files" role="dialog" aria-modal="true" aria-labelledby="single-files-title" style="display:none"><h2 id="single-files-title">Download your files</h2><ul><li><div><p>'''+NAME+'''</p><p>File 1 of 1</p><p>2 MB</p>'''+control+'''</div></li></ul></section></main><script>
window.__muxUnifiedFixture='synthetic-unified-export-v1';window.__muxHandoffContrast='synthetic-handoff-contrast-v1';
const contrastMode='''+json.dumps(mode)+''';
function activation(){const a=navigator.userActivation;return {active:a&&typeof a.isActive==='boolean'?a.isActive:null,seen:a&&typeof a.hasBeenActive==='boolean'?a.hasBeenActive:null};}
function record(values){try{const q=new URLSearchParams();for(const k of Object.keys(values))q.set(k,values[k]===null?'unknown':String(values[k]));fetch('/fixture-meta?'+q.toString(),{cache:'no-store',keepalive:true}).catch(()=>{});}catch(ignored){}}
(function(){const originalPrompt=window.prompt;window.prompt=function(){const before=activation(),started=performance.now();try{return Reflect.apply(originalPrompt,this,arguments);}finally{const after=activation(),ms=performance.now()-started;record({kind:'prompt',before_active:before.active,before_seen:before.seen,after_active:after.active,after_seen:after.seen,duration:ms<10?'lt10ms':ms<100?'10to99ms':ms<1000?'100to999ms':'ge1000ms'});}};})();
function showSingleFiles(){record({kind:'root'});document.getElementById('single-files').style.display='block';document.getElementById('ready').style.display='block';document.documentElement.dataset.fixtureRootReturned='true';}
function singleDownload(event){
 const a=activation();
 if(!event||!event.isTrusted){if(event){event.preventDefault();event.stopPropagation();}record({kind:'ignored',trusted:false,active:a.active,seen:a.seen});return false;}
 let opened='not-called';
 if(contrastMode==='window-open'){const result=window.open('/fixture-parts/part-1.zip','_blank');opened=result===null?'null':'non-null';}
 record({kind:'handler',trusted:event.isTrusted,active:a.active,seen:a.seen,open_result:opened});
 if(contrastMode==='direct')location.href='/fixture-parts/part-1.zip';
 if(contrastMode==='about-blank')location.href='about:blank';
 if(contrastMode==='rejected-recover'){if(!window.fixtureRejectedOnce){window.fixtureRejectedOnce=true;location.href='about:blank';}else location.href='/fixture-parts/part-1.zip';}
 return true;
}
</script></body></html>'''
class Handler(BaseHTTPRequestHandler):
 protocol_version='HTTP/1.1'
 def log_message(self,*args):pass
 def reply(self,status,body=b'',headers=(),kind='other'):
  if isinstance(body,str):body=body.encode()
  self.send_response(status)
  for k,v in headers:self.send_header(k,v)
  self.send_header('Content-Length',str(len(body)));self.send_header('Connection','close');self.end_headers()
  if self.command!='HEAD':
   try:self.wfile.write(body)
   except (BrokenPipeError,ConnectionResetError):pass
  with LOCK:COUNTS[(kind,self.command,status)]+=1
 def do_POST(self):self.reply(405,'No mutations in fixture',kind='blocked-mutation')
 do_PUT=do_POST;do_PATCH=do_POST;do_DELETE=do_POST
 def do_HEAD(self):self.do_GET()
 def do_GET(self):
  if self.headers.get('Host','').split(':')[0].lower()!=HOST:self.reply(403,'Fixture origin required');return
  parsed=urlsplit(self.path);path=parsed.path;q=parse_qs(parsed.query)
  if path in {'/fixture-control','/fixture-stats'}:
   if self.headers.get('X-Mux-Fixture-Operator')!=OPERATOR:self.reply(403,'Operator required');return
   if path=='/fixture-control':
    mode=q.get('mode',['direct'])[0]
    if mode not in MODES:self.reply(400,'Unknown mode');return
    reset(mode);self.reply(200,json.dumps({'fixture':'synthetic-handoff-contrast-v1','mode':mode,'reset':True}),[('Content-Type','application/json')],kind='operator');return
   with LOCK:body=json.dumps({'fixture':'synthetic-handoff-contrast-v1','mode':STATE['mode'],'counts':[{'kind':k,'method':m,'status':s,'count':n} for (k,m,s),n in COUNTS.items()],'metadata':list(META)})
   self.reply(200,body,[('Content-Type','application/json')],kind='operator');return
  if path in {'/info_and_permissions','/info_and_permissions/','/info_and_permissions/dyi'}:
   self.reply(200,page(),[('Content-Type','text/html; charset=utf-8'),('Set-Cookie','ds_user_id=75310002; Path=/; Secure; SameSite=Lax'),('Set-Cookie','sessionid=mux-fixture-auth; Path=/; Secure; SameSite=Lax')],kind='activity');return
  if path=='/fixture-meta':
   kind=q.get('kind',[''])[0]
   schemas={'root':{},'ignored':{'trusted':{'false'},'active':{'true','false','unknown'},'seen':{'true','false','unknown'}},'prompt':{'before_active':{'true','false','unknown'},'before_seen':{'true','false','unknown'},'after_active':{'true','false','unknown'},'after_seen':{'true','false','unknown'},'duration':{'lt10ms','10to99ms','100to999ms','ge1000ms'}},'handler':{'trusted':{'true'},'active':{'true','false','unknown'},'seen':{'true','false','unknown'},'open_result':{'not-called','null','non-null'}}}
   if kind not in schemas or set(q)!={'kind',*schemas.get(kind,{})} or any(len(v)!=1 for v in q.values()) or any(q[k][0] not in allowed for k,allowed in schemas.get(kind,{}).items()):self.reply(400,'Coarse metadata only',kind='rejected-metadata');return
   value={'kind':kind}
   for k in schemas[kind]:value[k]=True if q[k][0]=='true' else False if q[k][0]=='false' else None if q[k][0]=='unknown' else q[k][0]
   with LOCK:META.append(value)
   self.reply(200,'ok',kind=kind);return
  if path=='/fixture-parts/part-1.zip':
   if 'ds_user_id=75310002' not in self.headers.get('Cookie',''):self.reply(401,'Synthetic account required',kind='auth');return
   headers=[('Content-Type','application/zip'),('Content-Disposition','attachment; filename="fixture-part-1.zip"'),('ETag','"synthetic-contrast-part1"')]
   r=self.headers.get('Range')
   if r:
    match=re.fullmatch(r'bytes=(\d*)-(\d*)',r)
    if not match or not any(match.groups()):self.reply(416,kind='range');return
    if match[1]:start=int(match[1]);end=min(int(match[2]) if match[2] else len(ZIP)-1,len(ZIP)-1)
    else:start=max(len(ZIP)-int(match[2]),0);end=len(ZIP)-1
    if start>end or start>=len(ZIP):self.reply(416,kind='range');return
    self.reply(206,ZIP[start:end+1],headers+[('Content-Range',f'bytes {start}-{end}/{len(ZIP)}')],kind='range');return
   self.reply(200,ZIP,headers,kind='attachment');return
  self.reply(404,kind='unknown')
def main():
 p=argparse.ArgumentParser();p.add_argument('--port',type=int,default=23443);a=p.parse_args()
 tls=ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER);tls.load_cert_chain(TLS/'tls.pem',TLS/'tls-key.pem');tls.set_alpn_protocols(['http/1.1'])
 with ThreadingHTTPServer(('127.0.0.1',a.port),Handler) as s:
  s.socket=tls.wrap_socket(s.socket,server_side=True);print(json.dumps({'fixture':'synthetic-handoff-contrast-v1','loopback_port':a.port}),flush=True);s.serve_forever()
if __name__=='__main__':main()
