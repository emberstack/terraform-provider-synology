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
// replaces that certificate's material in place (its services stay). With
// keepDefault, for the default certificate, it sends as_default as DSM's own
// editor does, so the certificate stays the default; it never makes another
// certificate the default.
func Import(ctx context.Context, c *client.Client, id, desc string, keepDefault bool, material Material) (Result, error) {
	defer dsm.Serialize(c, crtAPI)()

	files := []client.FilePart{
		{Field: "key", Name: "key.pem", Content: material.Key},
		{Field: "cert", Name: "cert.pem", Content: material.Certificate},
	}

	if len(material.Intermediate) > 0 {
		files = append(files, client.FilePart{Field: "inter_cert", Name: "inter_cert.pem", Content: material.Intermediate})
	}

	var raw json.RawMessage

	params := client.Params{"id": id, "desc": desc}
	if keepDefault {
		params["as_default"] = true
	}

	if err := c.CallUploadFiles(ctx, MethodImport, params, files, &raw); err != nil {
		return Result{}, err
	}

	return decodeResult(MethodImport, raw)
}

// SetDescription changes the description of certificate id. asDefault is
// whether it is the default certificate: as_default is then sent, as DSM's own
// editor does with every rename. MakeDefault makes another certificate the
// default.
func SetDescription(ctx context.Context, c *client.Client, id, desc string, asDefault bool) (Result, error) {
	defer dsm.Serialize(c, crtAPI)()

	var raw json.RawMessage

	params := client.Params{"id": id, "desc": desc}
	if asDefault {
		params["as_default"] = true
	}

	if err := c.Call(ctx, MethodSet, params, &raw); err != nil {
		return Result{}, err
	}

	return decodeResult(MethodSet, raw)
}

// MakeDefault makes cert, as DSM lists it, the default certificate in place of
// the one that is. DSM's editor has no call of its own for it: a set of the
// description carries as_default, so cert's description is sent as it is.
func MakeDefault(ctx context.Context, c *client.Client, cert Certificate) (Result, error) {
	return SetDescription(ctx, c, cert.ID, cert.Description, true)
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
// services DSM marks as not settable.
func SetService(ctx context.Context, c *client.Client, s Service, oldID, newID string) (Result, error) {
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
