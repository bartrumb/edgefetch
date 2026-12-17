package jobs

import (
	"strings"
	"testing"
)

func TestJobFeedWithLengthChangingText(t *testing.T) {
	for _, odd := range []string{strings.Repeat("\xff", 90), strings.Repeat("\u0130", 90), strings.Repeat("\u212a", 90)} {
		feed := `<rss><channel><title>` + odd + `</title><item><description>` + odd + `</description><title>Acme: Mechanic</title><link>https://weworkremotely.com/jobs/1</link></item></channel></rss>`
		got := ParsePublicJobFeedRecords("weworkremotely", feed)
		if len(got) != 1 || got[0].URL != "https://weworkremotely.com/jobs/1" {
			t.Errorf("job lost behind %q: %+v", odd[:4], got)
		}
	}
}
