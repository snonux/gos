package bluesky

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/snonux/gos/internal/colour"
)

const (
	// defaultPDS is used when the config sets no BlueskyPDS.
	defaultPDS = "https://bsky.social"
	// xrpcTimeout bounds each single API call, like mastodonTimeout.
	xrpcTimeout = 10 * time.Second
	// maxBlobSize is the largest image Bluesky accepts as a link card
	// thumbnail.
	maxBlobSize = 1_000_000
)

// client is a minimal AT Protocol XRPC client: just the three calls gos
// needs, on net/http, instead of pulling in the large indigo SDK.
type client struct {
	pds        string
	httpClient *http.Client
	// Set by login.
	accessJwt, did string
}

// newClient returns a client for the given PDS base URL, or for defaultPDS
// if pds is empty.
func newClient(pds string) *client {
	if pds == "" {
		pds = defaultPDS
	}
	return &client{pds: strings.TrimSuffix(pds, "/"), httpClient: &http.Client{}}
}

// login creates a session with the handle and app password and keeps the
// access token and account DID for the following calls.
func (c *client) login(ctx context.Context, handle, appPassword string) error {
	in := map[string]string{"identifier": handle, "password": appPassword}
	var out struct {
		AccessJwt string `json:"accessJwt"`
		DID       string `json:"did"`
	}
	if err := c.callJSON(ctx, "com.atproto.server.createSession", in, &out); err != nil {
		return err
	}
	if out.AccessJwt == "" || out.DID == "" {
		return errors.New("bluesky: createSession returned no access token or DID")
	}
	c.accessJwt, c.did = out.AccessJwt, out.DID
	return nil
}

// uploadBlob uploads an image and returns the blob reference that a record
// embeds (it is passed through as-is, so its exact shape does not matter
// here).
func (c *client) uploadBlob(ctx context.Context, data []byte, mimeType string) (json.RawMessage, error) {
	var out struct {
		Blob json.RawMessage `json:"blob"`
	}
	if err := c.call(ctx, "com.atproto.repo.uploadBlob", mimeType, bytes.NewReader(data), &out); err != nil {
		return nil, err
	}
	if len(out.Blob) == 0 {
		return nil, errors.New("bluesky: uploadBlob returned no blob")
	}
	return out.Blob, nil
}

// createPost stores rec in the logged-in account's repo and returns the new
// post's at:// URI.
func (c *client) createPost(ctx context.Context, rec postRecord) (string, error) {
	in := map[string]any{
		"repo":       c.did,
		"collection": postCollection,
		"record":     rec,
	}
	var out struct {
		URI string `json:"uri"`
	}
	err := c.callJSON(ctx, "com.atproto.repo.createRecord", in, &out)
	return out.URI, err
}

// callJSON is call with a JSON-encoded request body.
func (c *client) callJSON(ctx context.Context, nsid string, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return fmt.Errorf("bluesky %s: encoding request: %w", nsid, err)
	}
	return c.call(ctx, nsid, "application/json", bytes.NewReader(body), out)
}

// call POSTs body to the XRPC procedure nsid, authenticated once logged in,
// and decodes the JSON response into out (if not nil). A non-2xx response
// becomes an error carrying XRPC's error name and message.
func (c *client) call(ctx context.Context, nsid, contentType string, body io.Reader, out any) error {
	ctx, cancel := context.WithTimeout(ctx, xrpcTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.pds+"/xrpc/"+nsid, body)
	if err != nil {
		return fmt.Errorf("bluesky %s: creating request: %w", nsid, err)
	}
	req.Header.Set("Content-Type", contentType)
	if c.accessJwt != "" {
		req.Header.Set("Authorization", "Bearer "+c.accessJwt)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("bluesky %s: %w", nsid, err)
	}
	defer func() {
		if err := resp.Body.Close(); err != nil {
			// Log the error but don't fail the operation since we've already read the data
			colour.Errorln("Error closing response body:", err)
		}
	}()
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("bluesky %s: reading response: %w", nsid, err)
	}

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return xrpcError(nsid, resp.Status, respBody)
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(respBody, out); err != nil {
		return fmt.Errorf("bluesky %s: decoding response: %w", nsid, err)
	}
	return nil
}

// xrpcError builds the error for a failed call. XRPC errors are JSON like
// {"error":"AuthenticationRequired","message":"Invalid identifier or
// password"}; anything else is reported raw.
func xrpcError(nsid, status string, body []byte) error {
	var e struct {
		Error   string `json:"error"`
		Message string `json:"message"`
	}
	if json.Unmarshal(body, &e) == nil && e.Error != "" {
		return fmt.Errorf("bluesky %s failed with %s: %s: %s", nsid, status, e.Error, e.Message)
	}
	return fmt.Errorf("bluesky %s failed with %s: %s", nsid, status, string(body))
}
