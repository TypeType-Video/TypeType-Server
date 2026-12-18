package youtube

import (
	"bytes"
	"encoding/json"
	"testing"
)

func howThisWasMade(help string) string {
	return `{"engagementPanels":[{"engagementPanelSectionListRenderer":{"panelIdentifier":"engagement-panel-structured-description",
"content":{"structuredDescriptionContentRenderer":{"items":[{"expandableVideoDescriptionBodyRenderer":{"x":1}},
{"howThisWasMadeSectionViewModel":{"sectionTitle":{"content":"How this was made"},"bodyText":{"content":"Learn more",
"commandRuns":[{"startIndex":0,"length":10,"onTap":{"innertubeCommand":{"clickTrackingParams":"x",
"urlEndpoint":{"url":"//support.google.com/youtube` + help + `?hl=fr"}}}}]}}}]}}}}]}`
}

func TestAILabeledReadsTheSyntheticContentLink(t *testing.T) {
	cases := map[string]bool{
		howThisWasMade("/answer/15447836"): true,
		howThisWasMade("/answer/15569972"): false,
		`{"engagementPanels":[]}`:          false,
	}
	for body, want := range cases {
		m, err := decodePruned(bytes.NewReader([]byte(body)), nextSkip)
		if err != nil {
			t.Fatal(err)
		}
		var full map[string]any
		json.Unmarshal([]byte(body), &full)
		if got := aiLabeled(m); got != want || aiLabeled(full) != want {
			t.Fatalf("aiLabeled = %v pruned, %v full, want %v", got, aiLabeled(full), want)
		}
	}
}
