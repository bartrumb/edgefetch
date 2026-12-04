package jobs

import (
	"testing"
	"time"
)

// ghMultiCountryBoard is a synthetic Greenhouse board reply in the shape seen live: one posting listed in two US
// cities and two European ones, with a single EUR pay band.
const ghMultiCountryBoard = `{"jobs":[{
  "id": 4100001,
  "title": "Senior Software Engineer",
  "company_name": "Example Labs",
  "absolute_url": "https://job-boards.greenhouse.io/examplelabs/jobs/4100001",
  "updated_at": "2026-11-20T10:00:00Z",
  "location": {"name": "Atlanta, GA; Austin, TX; Lisbon; London"},
  "offices": [{"name": "Atlanta"}, {"name": "Austin"}, {"name": "Lisbon"}, {"name": "London"}],
  "pay_input_ranges": [{"min_cents": 6600000, "max_cents": 9100000, "currency_type": "EUR", "title": "Base salary"}],
  "content": "<p>Build things.</p>"
}],"meta":{"total":1}}`

func ghMultiCountryObservation(t *testing.T) SalaryObservation {
	t.Helper()
	res := FormatATSResponse("https://boards.greenhouse.io/examplelabs", ghMultiCountryBoard,
		"https://job-boards.greenhouse.io/examplelabs", nil, time.Unix(1_790_000_000, 0))
	if res == nil || len(res.Jobs) != 1 {
		t.Fatalf("greenhouse fixture did not parse to one job: %+v", res)
	}
	rec := res.Jobs[0]
	if rec.Pay == nil || rec.Pay.Currency != "EUR" {
		t.Fatalf("fixture pay = %+v", rec.Pay)
	}
	o, ok := SalaryObservationFromJob(rec, 1_790_000_000_000)
	if !ok {
		t.Fatalf("fixture rejected: %+v", rec)
	}
	return o
}

func TestSalaryEURBandIsNotAttributedToAtlanta(t *testing.T) {
	o := ghMultiCountryObservation(t)
	if o.Country == "US" || o.LocationBucket == "metro:atlanta" || o.LocationBucket == "metro:austin" {
		t.Fatalf("EUR band attributed to a US location: bucket=%q country=%q", o.LocationBucket, o.Country)
	}
	if o.LocationBucket != "metro:lisbon" || o.Country != "PT" {
		t.Fatalf("EUR band should be attributed to the euro-area location (Lisbon): bucket=%q country=%q", o.LocationBucket, o.Country)
	}
}

func TestSalaryCountryUSQueryGivesUSDWithMultiCountryEURPosting(t *testing.T) {
	now := int64(1_790_000_000_000)
	eur := ghMultiCountryObservation(t)
	usd := obsFixture("https://b.example/1", "Beta", "software engineer", "senior", "metro:new-york", "US", "USD", 150000, 190000, now)
	rep := AggregateSalaries([]SalaryObservation{eur, usd}, SalaryQuery{TitleFamily: "software engineer", LocationBucket: "country:US", NowMs: now})
	if rep.Currency != "USD" {
		t.Fatalf("country:US currency = %q (currencies %v), want USD", rep.Currency, rep.Currencies)
	}
	if rep.Matched != 1 || rep.Currencies["EUR"] != 0 {
		t.Fatalf("country:US must not match the EUR posting: matched=%d currencies=%v", rep.Matched, rep.Currencies)
	}
}

func TestSalaryCurrencyTiePrefersQueriedRegionCurrency(t *testing.T) {
	now := int64(1000 * dayMs)
	// Observations stored before currency-aware attribution can still pair EUR with a US bucket.
	obs := []SalaryObservation{
		obsFixture("https://a.example/1", "Alpha", "software engineer", "senior", "metro:atlanta", "US", "EUR", 66000, 91000, now),
		obsFixture("https://b.example/1", "Beta", "software engineer", "senior", "metro:new-york", "US", "USD", 150000, 190000, now),
		obsFixture("https://c.example/1", "Gamma", "software engineer", "senior", "metro:london", "GB", "EUR", 70000, 90000, now),
		obsFixture("https://d.example/1", "Delta", "software engineer", "senior", "metro:london", "GB", "GBP", 80000, 100000, now),
	}
	cases := []struct{ loc, want string }{
		{"country:US", "USD"},
		{"metro:new-york", "USD"},
		{"metro:atlanta", "EUR"}, // no tie: the only posting is EUR
		{"country:GB", "GBP"},
		{"London, UK", "GBP"},
	}
	for _, tc := range cases {
		rep := AggregateSalaries(obs, SalaryQuery{TitleFamily: "software engineer", LocationBucket: tc.loc, NowMs: now})
		if rep.Currency != tc.want {
			t.Errorf("%s: currency = %q (currencies %v), want %q", tc.loc, rep.Currency, rep.Currencies, tc.want)
		}
	}
	// An explicit currency still wins, and with no location the tie stays deterministic.
	if rep := AggregateSalaries(obs, SalaryQuery{TitleFamily: "software engineer", LocationBucket: "country:US", Currency: "eur", NowMs: now}); rep.Currency != "EUR" {
		t.Fatalf("explicit currency ignored: %q", rep.Currency)
	}
}

func TestSalaryLocationAttributionRequiresCurrencyFit(t *testing.T) {
	cases := []struct {
		name        string
		locs        []string
		wt          WorkplaceType
		cur         string
		bucket, iso string
	}{
		{"single matching", []string{"New York, NY"}, WorkplaceOnsite, "USD", "metro:new-york", "US"},
		{"single mismatching", []string{"New York, NY"}, WorkplaceOnsite, "EUR", LocationUnknown, ""},
		{"multi picks matching country", []string{"Atlanta, GA", "London"}, WorkplaceOnsite, "GBP", "metro:london", "GB"},
		{"multi none matching drops attribution", []string{"Atlanta, GA", "London"}, WorkplaceOnsite, "EUR", LocationUnknown, ""},
		{"semicolon list", []string{"Austin, TX; Hamburg, Germany"}, WorkplaceOnsite, "EUR", "country:DE", "DE"},
		{"remote keeps fitting country", []string{"Remote - US", "Remote - Portugal"}, WorkplaceRemote, "EUR", "remote", "PT"},
		{"remote mismatch drops country", []string{"Remote - US"}, WorkplaceRemote, "EUR", "remote", ""},
		{"unknown location unchanged", []string{"Somewhere"}, WorkplaceOnsite, "EUR", LocationUnknown, ""},
	}
	for _, tc := range cases {
		rec := payJob("https://boards.example.com/acme/jobs/9", "Senior Software Engineer", fp(90000), fp(120000), tc.cur, PayPeriodYear)
		rec.Locations, rec.WorkplaceType = tc.locs, tc.wt
		o, ok := SalaryObservationFromJob(rec, 1000)
		if !ok {
			t.Fatalf("%s: rejected", tc.name)
		}
		if o.LocationBucket != tc.bucket || o.Country != tc.iso {
			t.Errorf("%s: bucket=%q country=%q, want %q %q", tc.name, o.LocationBucket, o.Country, tc.bucket, tc.iso)
		}
	}
}
