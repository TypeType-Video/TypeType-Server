package plugins

import (
	"context"
	"encoding/json"
	"fmt"
)

// runTests calls each manifest test; each must succeed, and return items when it says so.
func runTests(ctx context.Context, mod *module) error {
	for i, t := range mod.manifest.Tests {
		out := testResult(t.Function)
		input := t.Input
		if input == nil {
			input = struct{}{}
		}
		if err := mod.call(ctx, t.Function, input, out); err != nil {
			return fmt.Errorf("tests[%d] %s: %s: %s", i, t.Function, err.Code, err.Detail)
		}
		if err := check(mod.policy(), out); err != nil {
			return fmt.Errorf("tests[%d] %s: %w", i, t.Function, err)
		}
		if t.NonEmpty && empty(out) {
			return fmt.Errorf("tests[%d] %s: returned nothing", i, t.Function)
		}
	}
	return nil
}

func testResult(fn string) any {
	switch fn {
	case FnSearch:
		return &SearchPage{}
	case FnVideo:
		return &Video{}
	case FnChannel:
		return &Channel{}
	case FnComments:
		return &CommentPage{}
	case FnTrending:
		return &VideoPage{}
	}
	return &json.RawMessage{}
}

func empty(out any) bool {
	switch v := out.(type) {
	case *SearchPage:
		return len(v.Items) == 0 && len(v.Channels) == 0
	case *Channel:
		return len(v.Videos) == 0
	case *CommentPage:
		return len(v.Comments) == 0
	case *VideoPage:
		return len(v.Items) == 0
	}
	return false
}
