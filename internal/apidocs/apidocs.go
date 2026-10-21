// Package apidocs menyimpan spec OpenAPI (Swagger 2.0) hasil `make docs` dari anotasi handler.
// swagger.json & swagger.yaml adalah file generate — jangan diedit manual; CI menjalankan
// `make docs-check`. Paket ini sengaja tanpa docs.go swag: swag tidak menjadi dependency runtime.
package apidocs

import _ "embed"

// Spec: swagger.json, disajikan GET /api/docs/openapi.json (ENABLE_API_DOCS).
//
//go:embed swagger.json
var Spec []byte
