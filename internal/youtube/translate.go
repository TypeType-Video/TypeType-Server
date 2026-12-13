package youtube

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"html"
	"net/url"
	"strings"
)

var ErrNoTranslation = errors.New("no translation")

// translateAction is the comment action behind the Translate link of youtube.com. The base64 must be the URL
// alphabet: YouTube answers 400 to a "+" or a "/", which most emojis produce.
func translateAction(text, language string) string {
	comment := protoBytes(nil, 1, protoBytes(nil, 1, []byte(text)))
	params := protoBytes(nil, 2, []byte(" "))
	params = protoBytes(params, 3, comment)
	params = protoBytes(params, 4, []byte(language))
	b := binary.AppendUvarint([]byte{1 << 3}, 22)
	b = append(b, 2<<3, 2)
	b = protoBytes(b, 3, []byte(" "))
	b = protoBytes(b, 5, []byte(" "))
	b = protoBytes(b, 23, []byte(" "))
	b = protoBytes(b, 31, params)
	return url.QueryEscape(base64.URLEncoding.EncodeToString(b))
}

func protoBytes(b []byte, field uint64, v []byte) []byte {
	b = binary.AppendUvarint(b, field<<3|2)
	b = binary.AppendUvarint(b, uint64(len(v)))
	return append(b, v...)
}

// Translate returns a comment in another language, through the translation youtube.com offers without an account.
// Both texts are in the form Comment.Text has.
func (c *Client) Translate(ctx context.Context, text, language string) (string, error) {
	source := html.UnescapeString(strings.ReplaceAll(text, "<br>", "\n"))
	res, err := c.Call(ctx, Web, "comment/perform_comment_action", map[string]any{"actions": []string{translateAction(source, language)}})
	if err != nil {
		return "", err
	}
	for _, m := range List(res, "frameworkUpdates", "entityBatchUpdate", "mutations") {
		out := Str(m, "payload", "commentEntityPayload", "translatedContent", "content")
		if out == "" {
			continue
		}
		if !strings.Contains(source, "\n\n") {
			out = strings.ReplaceAll(out, "\n\n", "\n")
		}
		return commentHTML(out), nil
	}
	return "", ErrNoTranslation
}

func commentHTML(text string) string {
	return strings.ReplaceAll(html.EscapeString(text), "\n", "<br>")
}
