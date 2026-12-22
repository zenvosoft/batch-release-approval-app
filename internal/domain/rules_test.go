package domain

import (
	"testing"
	"time"
)

func TestLastDayCounts(t *testing.T) {
	day := today()
	for _, c := range []struct {
		last time.Time
		want bool
	}{{time.Time{}, false}, {day, false}, {day.AddDate(0, 0, 1), false}, {day.AddDate(0, 0, -1), true}} {
		if got := over(c.last.UTC()); got != c.want && !c.last.IsZero() || c.last.IsZero() && over(c.last) {
			t.Errorf("over(%v) = %v, want %v", c.last, got, c.want)
		}
	}
}

func TestShipping(t *testing.T) {
	s := &Service{}
	day := today()
	free := Condition{Text: "x", Due: day}
	bound := Condition{Text: "x", Due: day, Recipient: "Plant 2"}
	for _, c := range []struct {
		name      string
		b         Batch
		recipient string
		may       bool
	}{
		{"hold", Batch{Status: StatusHold}, "A", false},
		{"blocked", Batch{Status: StatusBlocked}, "A", false},
		{"rejected", Batch{Status: StatusRejected}, "A", false},
		{"unknown status", Batch{}, "A", false},
		{"released", Batch{Status: StatusReleased}, "A", true},
		{"last day", Batch{Status: StatusReleased, Expires: day}, "A", true},
		{"expired", Batch{Status: StatusReleased, Expires: day.AddDate(0, 0, -1)}, "A", false},
		{"condition", Batch{Status: StatusConditional, Condition: free}, "A", true},
		{"condition ended", Batch{Status: StatusConditional, Condition: Condition{Due: day.AddDate(0, 0, -1)}}, "A", false},
		{"wrong recipient", Batch{Status: StatusConditional, Condition: bound}, "A", false},
		{"right recipient", Batch{Status: StatusConditional, Condition: bound}, "plant 2 ", true},
	} {
		if got := s.noShip(c.b, c.recipient) == ""; got != c.may {
			t.Errorf("%s: may ship %v, want %v", c.name, got, c.may)
		}
	}
}

func TestQuantities(t *testing.T) {
	if got := tidy(0.1 + 0.2); got != 0.3 {
		t.Errorf("tidy gave %v", got)
	}
	if got := (ProductFigures{Released: 3, Rejected: 1, First: 2}).FirstRate(); got != 50 {
		t.Errorf("first rate %v", got)
	}
	if (ProductFigures{}).FirstRate() != 0 {
		t.Error("no batches must give 0")
	}
}
