package jobs

import (
	"fmt"
	"math"
	"testing"
)

func TestValidateSalaryObservations(t *testing.T) {
	good := SalaryObservation{
		URL:         "https://jobs.example.com/role/1",
		TitleFamily: "software engineer",
		Company:     "Acme",
		Currency:    "USD",
		MinAnnual:   120000,
		MaxAnnual:   180000,
	}
	badURL := good
	badURL.URL = "ftp://invalid.example/1"
	badCurr := good
	badCurr.Currency = "INVALID"
	badNaN := good
	badNaN.MinAnnual = math.NaN()
	badNeg := good
	badNeg.MinAnnual = -100
	inverted := good
	inverted.MinAnnual, inverted.MaxAnnual = 200000, 100000

	got := ValidateSalaryObservations([]SalaryObservation{good, badURL, badCurr, badNaN, badNeg, inverted})
	if len(got) != 1 || got[0].URL != good.URL {
		t.Fatalf("expected only the valid observation, got %+v", got)
	}

	many := make([]SalaryObservation, MaxSalaryObservationsPerReply+25)
	for i := range many {
		o := good
		o.URL = fmt.Sprintf("https://jobs.example.com/role/%d", i)
		many[i] = o
	}
	capped := ValidateSalaryObservations(many)
	if len(capped) != MaxSalaryObservationsPerReply {
		t.Fatalf("expected cap of %d, got %d", MaxSalaryObservationsPerReply, len(capped))
	}
}
