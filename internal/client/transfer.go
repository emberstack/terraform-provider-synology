package client

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"slices"
	"strconv"
)

// MaxTransferBytes caps one upload or download: the size a file resource may
// manage.
const MaxTransferBytes = 16 << 20

// FilePart is one file of a multipart upload: the form field it travels in,
// its file name, and its content.
type FilePart struct {
	Field   string
	Name    string
	Content []byte
}

// CallUpload sends content as one file named filename, in the form field
// "file", with params: CallUploadFiles with one file part.
func (c *Client) CallUpload(ctx context.Context, m Method, p Params, filename string, content []byte, out any) error {
	return c.CallUploadFiles(ctx, m, p, []FilePart{{Field: "file", Name: filename, Content: content}}, out)
}

// CallUploadFiles sends files, with params, in a multipart/form-data POST:
// api, version, method and the session id first, then params in name order,
// then the file parts in the order given. DSM reads multipart values verbatim,
// even on a JSON-format API, so params are sent as plain text.
//
// It is a write: guarded, and never sent twice. When OutcomeUnknown reports
// the error, DSM may have stored the files, and the caller reads them back.
func (c *Client) CallUploadFiles(ctx context.Context, m Method, p Params, files []FilePart, out any) error {
	refuse := func(what string) error {
		return &RequestError{API: m.API, Method: m.Name, What: what}
	}

	if m.Kind != KindWrite || m.NoSession {
		return refuse("an upload must be a write that needs a session")
	}

	if len(files) == 0 {
		return refuse("an upload needs a file")
	}

	total := 0
	fileFields := map[string]bool{}

	for _, f := range files {
		if f.Field == "" || reservedParams[f.Field] || fileFields[f.Field] {
			return refuse("the file field " + strconv.Quote(f.Field) + " is empty, reserved or used twice")
		}

		if _, ok := p[f.Field]; ok {
			return refuse("the file field " + strconv.Quote(f.Field) + " is also a parameter")
		}

		if why := leafProblem(f.Name); why != "" {
			return refuse("the file name " + why)
		}

		fileFields[f.Field] = true
		total += len(f.Content)
	}

	if total > MaxTransferBytes {
		return refuse("the upload is larger than " + SizeText(MaxTransferBytes))
	}

	fields := url.Values{}
	if err := encodePlain(p, fields); err != nil {
		return refuse(err.Error())
	}

	ex, err := c.prepare(ctx, m, p)
	if err != nil {
		return err
	}

	names := make([]string, 0, len(files))
	for _, f := range files {
		names = append(names, f.Field)
	}

	ex.keys = requestKeys(m, fields, names...)
	ex.body = func(sid Secret) ([]byte, string, error) {
		return multipartBody(m, ex.version, sid, fields, files)
	}

	return c.sendInto(ctx, ex, out)
}

// encodePlain encodes upload parameters as plain text.
func encodePlain(p Params, fields url.Values) error {
	for key, value := range p {
		if reservedParams[key] {
			return fmt.Errorf("parameter %q is set by the client", key)
		}

		if s, ok := value.(Secret); ok {
			value = s.reveal()
		}

		switch v := value.(type) {
		case string:
			fields.Set(key, v)
		case bool:
			fields.Set(key, strconv.FormatBool(v))
		case int:
			fields.Set(key, strconv.Itoa(v))
		case int64:
			fields.Set(key, strconv.FormatInt(v, 10))
		default:
			return fmt.Errorf("parameter %q: an upload takes strings, booleans and integers, not %T", key, value)
		}
	}

	return nil
}

func multipartBody(m Method, version int, sid Secret, fields url.Values, files []FilePart) ([]byte, string, error) {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)

	head := [][2]string{{"api", m.API}, {"version", strconv.Itoa(version)}, {"method", m.Name}, {"_sid", sid.reveal()}}
	for _, k := range slices.Sorted(maps.Keys(fields)) {
		head = append(head, [2]string{k, fields.Get(k)})
	}

	for _, kv := range head {
		if err := w.WriteField(kv[0], kv[1]); err != nil {
			return nil, "", err
		}
	}

	for _, f := range files {
		part, err := w.CreateFormFile(f.Field, f.Name)
		if err != nil {
			return nil, "", err
		}

		if _, err := part.Write(f.Content); err != nil {
			return nil, "", err
		}
	}

	if err := w.Close(); err != nil {
		return nil, "", err
	}

	return buf.Bytes(), w.FormDataContentType(), nil
}

// CallDownload runs a download method and returns the file's bytes, refusing
// a file larger than limit. DSM answers a download with the file itself and a
// failure with a JSON envelope. Which one arrived is decided from the response
// headers, because a file may itself look like an envelope: an attachment is
// file content, an application/json reply without one is an envelope, an HTML
// page is a crashed handler, and anything else is unexpected.
//
// It is a read: sent once more after a new sign-in.
func (c *Client) CallDownload(ctx context.Context, m Method, p Params, limit int) ([]byte, error) {
	if m.Kind != KindRead || m.NoSession {
		return nil, &RequestError{API: m.API, Method: m.Name, What: "a download must be a read that needs a session"}
	}

	form := url.Values{}
	if err := encodeParams(m.Format, p, form); err != nil {
		return nil, &RequestError{API: m.API, Method: m.Name, What: err.Error()}
	}

	ex, err := c.prepare(ctx, m, p)
	if err != nil {
		return nil, err
	}

	ex.limit = limit
	ex.download = true
	ex.setForm(form)

	var file []byte

	err = c.send(ctx, ex, func(resp *http.Response, body []byte) error {
		reply := newDownloadReply(resp)

		switch {
		case reply.isFile:
			file = body
			return nil
		case isSuccess(resp) && isHTML(resp, body):
			return &CrashError{API: m.API, Method: m.Name, StatusCode: resp.StatusCode}
		case isSuccess(resp) && reply.mediaType != "application/json":
			return &UnexpectedReplyError{API: m.API, Method: m.Name, What: "the reply is neither an attachment nor a JSON envelope"}
		case resp.StatusCode == http.StatusNotFound:
			// DSM answers a download of a missing file with an HTML 404
			// page, not an envelope.
			return &HTTPError{API: m.API, Method: m.Name, StatusCode: resp.StatusCode}
		}

		if _, err := decodeResponse(m, ex.version, resp, body); err != nil {
			return err
		}

		return &UnexpectedReplyError{API: m.API, Method: m.Name, What: "DSM answered a download with a success envelope instead of the file"}
	})

	return file, err
}

// downloadReply is what the reply to a download is decided by: its media type
// and whether it names an attachment. isFile is the decision: the body is the
// file's content.
type downloadReply struct {
	mediaType  string
	attachment bool
	isFile     bool
}

func newDownloadReply(resp *http.Response) downloadReply {
	mediaType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	disposition, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Disposition"))
	attachment := disposition == "attachment"

	return downloadReply{mediaType: mediaType, attachment: attachment, isFile: attachment && isSuccess(resp)}
}

// SizeText renders a byte count in MiB when it is a whole number of them.
func SizeText(n int) string {
	if n >= 1<<20 && n%(1<<20) == 0 {
		return strconv.Itoa(n>>20) + " MiB"
	}

	return strconv.Itoa(n) + " bytes"
}
