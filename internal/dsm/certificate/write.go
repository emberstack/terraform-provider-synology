package certificate

import (
	"context"
	"encoding/json"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// Material is what an import sends: PEM text. Key is the private key; it
// travels only in the request body, never in a log or a recording.
type Material struct {
	Key          []byte
	Certificate  []byte
	Intermediate []byte
}

// Result is what a write answered.
type Result struct {
	// ID is the certificate an import created or replaced, when DSM says.
	ID string
	// RestartHTTPD reports that DSM restarts its web server, during which
	// requests fail for some seconds.
	RestartHTTPD bool
}

func decodeResult(m client.Method, raw json.RawMessage) (Result, error) {
	var data struct {
		ID           *string `json:"id"`
		RestartHTTPD *bool   `json:"restart_httpd"`
	}

	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &data); err != nil {
			return Result{}, &client.UnexpectedReplyError{API: m.API, Method: m.Name, What: "the reply is not an object"}
		}
	}

	r := Result{}
	if data.ID != nil {
		r.ID = *data.ID
	}

	if data.RestartHTTPD != nil {
		r.RestartHTTPD = *data.RestartHTTPD
	}

	return r, nil
}

// Import imports material as a new certificate described desc, or, with id,
// replaces that certificate's material in place (its services stay). It never
// makes the certificate the default.
func Import(ctx context.Context, c *client.Client, id, desc string, material Material) (Result, error) {
	defer dsm.Serialize(c, crtAPI)()

	files := []client.FilePart{
		{Field: "key", Name: "key.pem", Content: material.Key},
		{Field: "cert", Name: "cert.pem", Content: material.Certificate},
	}

	if len(material.Intermediate) > 0 {
		files = append(files, client.FilePart{Field: "inter_cert", Name: "inter_cert.pem", Content: material.Intermediate})
	}

	var raw json.RawMessage

	if err := c.CallUploadFiles(ctx, MethodImport, client.Params{"id": id, "desc": desc}, files, &raw); err != nil {
		return Result{}, err
	}

	return decodeResult(MethodImport, raw)
}

// SetDescription changes the description of certificate id. It never makes
// the certificate the default.
func SetDescription(ctx context.Context, c *client.Client, id, desc string) (Result, error) {
	defer dsm.Serialize(c, crtAPI)()

	var raw json.RawMessage

	if err := c.Call(ctx, MethodSet, client.Params{"id": id, "desc": desc}, &raw); err != nil {
		return Result{}, err
	}

	return decodeResult(MethodSet, raw)
}

// Delete deletes certificate id.
func Delete(ctx context.Context, c *client.Client, id string) (Result, error) {
	defer dsm.Serialize(c, crtAPI)()

	var raw json.RawMessage

	if err := c.Call(ctx, MethodDelete, client.Params{"ids": []string{id}}, &raw); err != nil {
		return Result{}, err
	}

	return decodeResult(MethodDelete, raw)
}

// SetService moves service s from the certificate oldID to newID. It refuses
// DSM's own web service, and services DSM marks as not settable.
func SetService(ctx context.Context, c *client.Client, s Service, oldID, newID string) (Result, error) {
	if s.IsDSMWeb() {
		return Result{}, &client.RequestError{API: MethodServiceSet.API, Method: MethodServiceSet.Name,
			What: "the provider never moves DSM's own web service (system/default) to another certificate"}
	}

	if s.UserSettable != nil && !*s.UserSettable {
		return Result{}, &client.RequestError{API: MethodServiceSet.API, Method: MethodServiceSet.Name,
			What: "DSM does not let this service's certificate be changed"}
	}

	defer dsm.Serialize(c, serviceAPI)()

	row := map[string]any{"service": s.raw, "old_id": oldID, "id": newID}

	var raw json.RawMessage

	if err := c.Call(ctx, MethodServiceSet, client.Params{"settings": []map[string]any{row}}, &raw); err != nil {
		return Result{}, err
	}

	return decodeResult(MethodServiceSet, raw)
}
