package hora

import (
	"testing"
	"time"
)

func TestMadrid(t *testing.T) {
	for in, want := range map[string]string{"2026-01-15T12:00:00Z": "13:00", "2026-07-15T12:00:00Z": "14:00"} {
		at, err := time.Parse(time.RFC3339, in)
		if err != nil {
			t.Fatal(err)
		}
		if got := at.In(Madrid).Format("15:04"); got != want {
			t.Errorf("%s son las %s, quiero %s", in, got, want)
		}
	}
}
