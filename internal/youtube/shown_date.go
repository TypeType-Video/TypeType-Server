package youtube

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

var writtenDate = regexp.MustCompile(`(\p{L}{3})\p{L}*\.? (\d{1,2}), (\d{4})`)

// writtenMonths are the first letters of the months in English and in the Zulu of the metadata requests.
var writtenMonths = map[string]time.Month{
	"jan": time.January, "feb": time.February, "mar": time.March, "mas": time.March, "apr": time.April, "eph": time.April,
	"may": time.May, "mey": time.May, "jun": time.June, "jul": time.July, "aug": time.August, "aga": time.August,
	"sep": time.September, "oct": time.October, "okt": time.October, "nov": time.November, "dec": time.December, "dis": time.December,
}

// shownDate is the date written under the title of the page. The player answer has the exact time, but loses it with
// the rest of its details when YouTube refuses the exit. A video of the last two days keeps its "5 hours ago", closer
// than the day alone; a date still to come is the one of a premiere, not of an upload.
func shownDate(primary map[string]any, now time.Time) (time.Time, bool) {
	ago, recent := TimeAgo(Text(primary["relativeDateText"]), now)
	if recent && now.Sub(ago) < 48*time.Hour {
		return ago, true
	}
	if m := writtenDate.FindStringSubmatch(Text(primary["dateText"])); m != nil {
		day, _ := strconv.Atoi(m[2])
		year, _ := strconv.Atoi(m[3])
		if month, ok := writtenMonths[strings.ToLower(m[1])]; ok {
			t := time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
			return t, !t.After(now)
		}
	}
	return ago, recent
}
