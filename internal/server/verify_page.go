package server

import (
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"net/http"
)

// The link secret stays in memory and is submitted only with the new credentials.
const verifyScript = `(()=>{const token=new URLSearchParams(location.hash.slice(1)).get('token');history.replaceState(null,'',location.pathname);const status=document.getElementById('status'),form=document.getElementById('form');if(!token){status.textContent='驗證連結無效，請重新申請。';return;}form.hidden=false;status.textContent='請設定名稱與密碼以完成註冊。';form.addEventListener('submit',async(e)=>{e.preventDefault();const button=document.getElementById('submit');button.disabled=true;try{const r=await fetch('/auth/email/verify',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({token,display_name:document.getElementById('name').value,password:document.getElementById('password').value})});if(r.status===204){form.hidden=true;form.reset();status.textContent='註冊完成，信箱已驗證。';}else{status.textContent='資料無效或連結已過期，請確認輸入或重新申請。';}}catch(e){status.textContent='目前無法完成註冊，請稍後再試。';}finally{button.disabled=false;}});})();`

func verificationPage(w http.ResponseWriter, r *http.Request) {
	sum := sha256.Sum256([]byte(verifyScript))
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", fmt.Sprintf("default-src 'none'; connect-src 'self'; script-src 'sha256-%s'; base-uri 'none'; frame-ancestors 'none'; form-action 'none'", base64.StdEncoding.EncodeToString(sum[:])))
	_, _ = fmt.Fprintf(w, `<!doctype html><html lang="zh-Hant"><head><meta charset="utf-8"><title>完成註冊</title></head><body><main><h1>完成註冊</h1><p id="status" role="status">請稍候。</p><form id="form" hidden><label>名稱 <input id="name" required maxlength="100" autocomplete="name"></label><label>密碼 <input id="password" type="password" required minlength="12" autocomplete="new-password"></label><button id="submit" type="submit">完成註冊</button></form><noscript>請啟用 JavaScript 以完成註冊。</noscript></main><script>%s</script></body></html>`, verifyScript)
}
