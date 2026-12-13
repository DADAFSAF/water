package transport

import (
	"io"
	"net/http"

	"github.com/DADAFSAF/water/doc/external"
	swagger "github.com/swaggo/files/v2"
)

func documentation(mux *http.ServeMux) {
	mux.HandleFunc("GET /openapi.json", document("application/json", external.Contract()))
	mux.HandleFunc("GET /docs", document("text/html; charset=utf-8", `<!doctype html><html lang="zh-CN"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Water API</title>
 <link rel="stylesheet" href="/docs/swagger-ui.css"><div id="swagger-ui"></div>
 <script src="/docs/swagger-ui-bundle.js"></script><script src="/docs/init.js"></script></html>`))
	mux.HandleFunc("GET /docs/init.js", document("text/javascript", `SwaggerUIBundle({url:'/openapi.json',dom_id:'#swagger-ui',validatorUrl:null,supportedSubmitMethods:[],defaultModelsExpandDepth:1});`))
	for _, name := range []string{"swagger-ui.css", "swagger-ui-bundle.js"} {
		mux.HandleFunc("GET /docs/"+name, func(w http.ResponseWriter, r *http.Request) { http.ServeFileFS(w, r, swagger.FS, name) })
	}
}
func document(contentType, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; frame-ancestors 'none'")
		if _, err := io.WriteString(w, body); err != nil {
			return
		}
	}
}
