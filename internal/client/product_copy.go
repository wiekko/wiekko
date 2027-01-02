// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2

package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"time"
)

// ImportedProduct is the outcome of a product import (FR-179).
type ImportedProduct struct {
	Product     Product        `json:"product"`
	Rows        map[string]int `json:"rows"`
	LostDefects []struct {
		Identifier string `json:"identifier"`
		Campaign   string `json:"campaign"`
		TestTitle  string `json:"test_title"`
	} `json:"lost_defects"`
}

// stream performs a request whose body or response may be too large for
// memory and for the usual timeout. It is not repeated. The caller closes the
// response, which has a success status.
func (c *Client) stream(ctx context.Context, method, path string, body io.Reader, contentType string) (*http.Response, error) {
	target, err := c.resolve(path)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return nil, err
	}
	h := *c.httpClient
	h.Timeout = 0
	if body != nil {
		req.Header.Set("Content-Type", contentType)
		// Wait for the server to accept the request before sending all of it.
		req.Header.Set("Expect", "100-continue")
		transport, ok := h.Transport.(*http.Transport)
		if h.Transport == nil {
			transport, ok = http.DefaultTransport.(*http.Transport)
		}
		if ok {
			transport = transport.Clone()
			transport.ExpectContinueTimeout = 5 * time.Second
			defer transport.CloseIdleConnections()
			h.Transport = transport
		}
	}
	if c.userAgent != "" {
		req.Header.Set("User-Agent", c.userAgent)
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := h.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return nil, &TransportError{Method: method, URL: target, Err: err}
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		defer func() { _ = resp.Body.Close() }()
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return nil, parseAPIError(&Response{StatusCode: resp.StatusCode, Header: resp.Header, Body: data})
	}
	return resp, nil
}

// ExportProduct writes a complete product to w and returns the size.
func (c *Client) ExportProduct(ctx context.Context, productID string, w io.Writer) (int64, error) {
	resp, err := c.stream(ctx, http.MethodGet, productPath(productID, "export"), nil, "")
	if err != nil {
		return 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	n, err := io.Copy(w, resp.Body) // fails if the file is cut short
	if err != nil {
		return n, fmt.Errorf("receive the product: %w", err)
	}
	return n, nil
}

// ImportProduct adds an exported product to the server. users maps usernames
// in the file to users of the server.
func (c *Client) ImportProduct(ctx context.Context, file io.Reader, users map[string]string) (*ImportedProduct, error) {
	pr, pw := io.Pipe()
	defer func() { _ = pr.Close() }() // ends the writer if the server answers early
	form := multipart.NewWriter(pw)
	go func() {
		err := func() error {
			if len(users) > 0 {
				w, err := form.CreateFormField("users")
				if err != nil {
					return err
				}
				if err := json.NewEncoder(w).Encode(users); err != nil {
					return err
				}
			}
			w, err := form.CreateFormFile("file", "product.zip")
			if err != nil {
				return err
			}
			if _, err := io.Copy(w, file); err != nil {
				return err
			}
			return form.Close()
		}()
		_ = pw.CloseWithError(err)
	}()
	resp, err := c.stream(ctx, http.MethodPost, "/admin/products/import", pr, form.FormDataContentType())
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	var env struct {
		Data ImportedProduct `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}
	return &env.Data, nil
}
