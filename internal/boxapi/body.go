package boxapi

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
)

// Body is one config as the apps endpoint serves it: the bytes, a gzip copy for a client
// that asks for one, and the ETag both answer with. It is built once per config read, so
// a request serialises nothing and writes memory.
type Body struct {
	Plain []byte
	Gzip  []byte
	ETag  string
}

// appsDoc is the contract's Apps: the app list without the Service whose endpoints decide
// each status, and without where sign-out goes.
type appsDoc struct {
	Host  string    `json:"host"`
	S5N   string    `json:"s5n,omitempty"`
	Theme string    `json:"theme,omitempty"`
	Apps  []wireApp `json:"apps"`
}

// wireApp is the contract's App: every key an instance has, and no Service.
type wireApp struct {
	ID      string `json:"id"`
	App     string `json:"app"`
	Title   string `json:"title"`
	Group   string `json:"group"`
	Href    string `json:"href"`
	Version string `json:"version,omitempty"`
}

// newBody is the whole serialisation of one config: the array, its gzip copy and the
// ETag a re-validation compares.
func newBody(c *Config) (Body, error) {
	doc := appsDoc{Host: c.Host, S5N: c.S5N, Theme: c.Theme, Apps: make([]wireApp, 0, len(c.Apps))}
	for _, a := range c.Apps {
		doc.Apps = append(doc.Apps, wireApp{
			ID: a.ID, App: a.App, Title: a.Title, Group: a.Group, Href: a.Href, Version: a.Version,
		})
	}
	plain, err := json.Marshal(doc)
	if err != nil {
		return Body{}, err
	}
	var buf bytes.Buffer
	zw, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		return Body{}, err
	}
	if _, err := zw.Write(plain); err != nil {
		return Body{}, err
	}
	if err := zw.Close(); err != nil {
		return Body{}, err
	}
	sum := sha256.Sum256(plain)
	return Body{Plain: plain, Gzip: buf.Bytes(), ETag: `"` + hex.EncodeToString(sum[:16]) + `"`}, nil
}
