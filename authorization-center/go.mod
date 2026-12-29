module github.com/prismhub/authcenter

go 1.26.0

require (
	github.com/prismhub/license v0.0.0
	golang.org/x/crypto v0.62.0
)

require golang.org/x/sys v0.51.0 // indirect

replace github.com/prismhub/license => ../license/go
