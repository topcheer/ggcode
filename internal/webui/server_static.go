package webui

import (
	"bytes"
	"io/fs"
	"net/http"
)

const authScript = `<script>
(function(){
	var m=location.hash.match(/token=([a-f0-9]+)/);
	// 会话持久化:首次经 #token= 进入时存 sessionStorage,刷新/再开同源标签页
	// 不再丢凭证(此前 replaceState 抹掉 hash 后刷新即失联,WS 403 无限重试)
	var t=m?m[1]:sessionStorage.getItem('ggcode-ws-token');
	if(!t)return;
	if(m)try{sessionStorage.setItem('ggcode-ws-token',t)}catch(e){}
	// Keep the query string: embedded hosts (VS Code webview) pass
	// ?embed=...&view=... alongside the #token= fragment.
	history.replaceState(null,'',location.pathname+location.search);
	var origFetch=window.fetch;
	window.fetch=function(url,opts){
		opts=opts||{};
		opts.headers=opts.headers||{};
		if(typeof opts.headers.set==='function'){opts.headers.set('Authorization','Bearer '+t)}
		else{opts.headers['Authorization']='Bearer '+t}
		return origFetch(url,opts);
	};
	var OrigWS=window.WebSocket;
	window.WebSocket=function(url,protocols){
		if(url.indexOf('token=')===-1)url+=(url.indexOf('?')===-1?'?':'&')+'token='+t;
		if(protocols)return new OrigWS(url,protocols);
		return new OrigWS(url);
	};
	window.WebSocket.prototype=OrigWS.prototype;
	// #1858 case 3: OPEN/CONNECTING/CLOSING/CLOSED are constructor-owned
	// statics, not prototype members - without copying them the SPA's
	// readyState === WebSocket.OPEN checks compared against undefined and
	// were always false.
	window.WebSocket.OPEN=OrigWS.OPEN;
	window.WebSocket.CONNECTING=OrigWS.CONNECTING;
	window.WebSocket.CLOSING=OrigWS.CLOSING;
	window.WebSocket.CLOSED=OrigWS.CLOSED;
})();
</script>`

func (s *Server) serveSPA(w http.ResponseWriter, r *http.Request) {

	data, err := fs.ReadFile(spafs, "index.html")
	if err != nil {

		data, err = fs.ReadFile(spaFS, "dist/index.html")
		if err != nil {
			http.Error(w, "SPA not found: "+err.Error(), http.StatusNotFound)
			return
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")

	if idx := bytes.Index(data, []byte("<head>")); idx != -1 {
		var buf bytes.Buffer
		buf.Write(data[:idx+6])
		buf.WriteString(authScript)
		buf.Write(data[idx+6:])
		data = buf.Bytes()
	}
	_, _ = w.Write(data)
}
