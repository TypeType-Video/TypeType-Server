package plugins

import (
	"bytes"
	"io"
	"mime/multipart"
	"net/textproto"
)

// FormField is one field of a multipart form. With Sound, it is a file that holds the piece of sound being heard:
// the plugin never handles the sound itself, it only says where the server sends it.
type FormField struct {
	Name     string `json:"name"`
	Value    string `json:"value,omitempty"`
	FileName string `json:"fileName,omitempty"`
	Sound    bool   `json:"sound,omitempty"`
}

const (
	maxFormFields = 32
	audioMime     = "audio/aac"
)

// formBody writes the form without copying the sound.
func formBody(fields []FormField, sound []byte) (body io.Reader, size int64, mime string, err error) {
	if len(fields) > maxFormFields {
		return nil, 0, "", &fetchFail{"bad_request", "too many form fields"}
	}
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	cut := -1
	for _, f := range fields {
		if !f.Sound && f.FileName == "" {
			w.WriteField(f.Name, f.Value)
			continue
		}
		h := textproto.MIMEHeader{"Content-Disposition": {multipart.FileContentDisposition(f.Name, f.FileName)}}
		if f.Sound {
			if sound == nil || cut >= 0 {
				return nil, 0, "", &fetchFail{"bad_request", "there is no sound to send, or it is sent twice"}
			}
			h.Set("Content-Type", audioMime)
		}
		part, err := w.CreatePart(h)
		if err != nil {
			return nil, 0, "", err
		}
		if f.Sound {
			cut = buf.Len()
			continue
		}
		io.WriteString(part, f.Value)
	}
	w.Close()
	if buf.Len() > maxLocalBody {
		return nil, 0, "", &fetchFail{"bad_request", "request body too large"}
	}
	if cut < 0 {
		return &buf, int64(buf.Len()), w.FormDataContentType(), nil
	}
	b := buf.Bytes()
	return io.MultiReader(bytes.NewReader(b[:cut]), bytes.NewReader(sound), bytes.NewReader(b[cut:])),
		int64(len(b) + len(sound)), w.FormDataContentType(), nil
}
