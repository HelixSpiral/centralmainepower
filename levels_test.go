package centralmainepower_test

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/HelixSpiral/centralmainepower/v3"
)

const (
	root  = "https://ecmp.cmpco.com/OutageReports/CMP.html"
	state = `Update: Jan 01, 2025 01:00 PM<table>
<tr><th>County</th><th>Total Customers by County</th><th>Customers Without Power</th></tr>
<tr><td><a href='A.html'>Fable</a></td><td>1,200</td><td>3</td></tr>
<tr><td>Quiet</td><td>1</td><td>0</td></tr>
<tr><th>Total</th><th>1,201</th><th>3</th></tr></table>`
	county = `<table><tr><th>Municipality/Township</th><th>Total Customers by Municipality/Township</th><th>Customers<br>Without Power</th></tr>
<tr><td><a href="B.html">Fox &amp; Owl</a></td><td>1,000</td><td>2</td></tr>
<tr><td><a href="/OutageReports/C.html">Fox &amp; Owl</a></td><td>200</td><td>1</td></tr>
<tr><th>Total</th><th>1,200</th><th>3</th></tr></table>`
	town = `<table><tr><th>Street</th><th>&nbsp;</th><th>Customers Without Power</th><th>Estimated Restoration</th></tr>
<tr><td>Star's Way</td><td></td><td>1</td><td>Assessing</td></tr>
<tr><td>Moon &amp; Sky</td><td></td><td>1</td><td></td></tr>
<tr><th colspan="2">Total</th><th>2</th><th></th></tr></table>`
	empty = "No reported electricity outages are in our system."
)

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func mock(t *testing.T, pages ...string) (centralmainepower.Client, *[]string) {
	t.Helper()
	var calls []string
	rt := transport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "ecmp.cmpco.com" || r.URL.Scheme != "https" || r.Header.Get("X-Test") != "ok" || r.Method != "GET" {
			t.Fatalf("unexpected request %s", r.URL)
		}
		calls = append(calls, r.URL.Path)
		if len(calls) > len(pages) {
			t.Fatal("unexpected request")
		}
		page := pages[len(calls)-1]
		resp := &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(page))}
		switch page {
		case "redirect":
			resp.StatusCode = 302
			resp.Header.Set("Location", "https://elsewhere.invalid/x.html")
		case "failure":
			resp.StatusCode = 503
		case "offline":
			return nil, io.ErrUnexpectedEOF
		}
		return resp, nil
	})
	return centralmainepower.New(&centralmainepower.Config{Client: &http.Client{Transport: rt}, ReqHeaders: http.Header{"X-Test": {"ok"}}}), &calls
}

func TestOnDemand(t *testing.T) {
	c, calls := mock(t, state, state, county+county, town+town, empty)
	report, err := c.Outage.Latest()
	if err != nil || report.Counties["Fable"].WithoutPower != "3" || len(*calls) != 1 {
		t.Fatal(report, err)
	}
	towns, err := c.Outage.Towns(" fable ")
	if err != nil || len(towns) != 2 || towns[0].Name != "Fox & Owl" || towns[0].Total != "1,000" || towns[1].WithoutPower != "1" || len(*calls) != 3 {
		t.Fatal(err)
	}
	data, err := json.Marshal(towns[1])
	if err != nil || string(data) != `{"Name":"Fox \u0026 Owl","Total":"200","WithoutPower":"1"}` {
		t.Fatalf("unexpected town JSON %s (%v)", data, err)
	}
	if towns[0] == towns[1] {
		t.Fatal("distinct towns compare equal")
	}
	streets, err := towns[0].Streets()
	if err != nil || len(streets) != 2 || streets[0].Name != "Star's Way" || streets[0].WithoutPower != "1" || streets[0].EstimatedRestoration != "Assessing" || streets[1].Name != "Moon & Sky" || streets[1].EstimatedRestoration != "" {
		t.Fatal(streets, err)
	}
	other, err := towns[1].Streets()
	if err != nil || len(other) != 0 {
		t.Fatal(other, err)
	}
	if strings.Join(*calls, ",") != "/OutageReports/CMP.html,/OutageReports/CMP.html,/OutageReports/A.html,/OutageReports/B.html,/OutageReports/C.html" {
		t.Fatal(*calls)
	}
}

func TestEmpty(t *testing.T) {
	for _, pages := range [][]string{{empty}, {state, empty}, {state}} {
		c, _ := mock(t, pages...)
		name := "Fable"
		if pages[0] == state && len(pages) == 1 {
			name = "Quiet"
		}
		if rows, err := c.Outage.Towns(name); err != nil || len(rows) != 0 {
			t.Fatal(err)
		}
	}
}

func TestInvalidReports(t *testing.T) {
	c, _ := mock(t)
	if _, err := c.Outage.Towns(" "); err == nil {
		t.Fatal("empty county")
	}
	for _, link := range []string{"//elsewhere.invalid/a.html", "http://ecmp.cmpco.com/OutageReports/X.html", "../X.html", "%2e%2e/X.html", "https://user@ecmp.cmpco.com/OutageReports/X.html", "%zz"} {
		c, _ := mock(t, strings.Replace(state, "A.html", link, 1))
		if _, err := c.Outage.Towns("Fable"); err == nil {
			t.Errorf("accepted %s", link)
		}
	}
	for _, pages := range [][]string{{"redirect"}, {"failure"}, {"broken"}, {state, "failure"}, {state, "redirect"}, {state, strings.Replace(county, "1,000", "?", 1)}, {state, strings.Replace(county, "B.html", "//elsewhere.invalid/X.html", 1)}, {state, strings.Replace(county, "Municipality/Township", "Other", 1)}} {
		c, _ := mock(t, pages...)
		if _, err := c.Outage.Towns("Fable"); err == nil {
			t.Error("accepted invalid report")
		}
	}
	c, _ = mock(t, state)
	if _, err := c.Outage.Towns("Unknown"); err == nil {
		t.Error("unknown county")
	}
	for _, page := range []string{"offline", "redirect", "failure", strings.Replace(town, "Estimated Restoration", "Other", 1)} {
		c, _ := mock(t, state, county, page)
		towns, err := c.Outage.Towns("Fable")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = towns[0].Streets(); err == nil || page == "offline" && !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatal(err)
		}
	}
}

func TestLatestCompatibility(t *testing.T) {
	var calls, redirects int
	client := &http.Client{
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			redirects++
			if len(via) != 1 || req.URL.Path != "/OutageReports/moved.html" {
				t.Fatal("unexpected redirect")
			}
			return nil
		},
		Transport: transport(func(r *http.Request) (*http.Response, error) {
			calls++
			switch calls {
			case 1, 2:
				if r.URL.String() != root {
					t.Fatalf("changed report target %s", r.URL)
				}
				return &http.Response{StatusCode: 302, Header: http.Header{"Location": {"moved.html"}}, Body: http.NoBody}, nil
			case 3:
				// Latest historically parses the response body even for non-200 responses.
				return &http.Response{StatusCode: 503, Body: io.NopCloser(strings.NewReader(empty))}, nil
			default:
				t.Fatal("unexpected request")
				return nil, nil
			}
		}),
	}
	c := centralmainepower.New(&centralmainepower.Config{Client: client, PowerStatsUrl: "https://unused.invalid/report.html"})
	if _, err := c.Outage.Towns("Fable"); err == nil || calls != 1 || redirects != 0 {
		t.Fatal(err, calls, redirects)
	}
	if report, err := c.Outage.Latest(); err != nil || !report.NoCurrentOutage || calls != 3 || redirects != 1 {
		t.Fatal(err, calls, redirects)
	}
	c, _ = mock(t, "offline")
	if _, err := c.Outage.Latest(); !errors.Is(err, io.ErrUnexpectedEOF) || !strings.HasPrefix(err.Error(), "error in http GET:") {
		t.Fatal(err)
	}
}

func TestDefaultRequest(t *testing.T) {
	calls := 0
	c := centralmainepower.New(&centralmainepower.Config{Client: &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.String() != "https://ecmp.cmpco.com/OutageReports/CMP.html" {
			t.Fatal("unexpected default URL")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(state))}, nil
	})}})
	if _, err := c.Outage.Latest(); err != nil || calls != 1 {
		t.Fatal(err, calls)
	}
}

func TestReportLayout(t *testing.T) {
	bad := strings.Replace(state, "Customers Without Power", "Other", 1)
	for _, page := range []string{bad, empty + bad, "<script>" + empty + "</script>", "<style>" + empty + "</style>", "<!--" + empty + "-->", "<div hidden>" + empty + "</div>"} {
		c, _ := mock(t, page)
		if _, err := c.Outage.Towns("Quiet"); err == nil {
			t.Errorf("accepted invalid page %q", page)
		}
	}
	for _, field := range []string{"Total Customers by Municipality/Township", "Municipality/Township"} {
		c, _ := mock(t, state, county+strings.Replace(county, field, "Other", 1))
		if rows, err := c.Outage.Towns("Fable"); err == nil || len(rows) > 0 {
			t.Errorf("accepted changed second header %s", field)
		}
	}
	page := "<script>" + empty + "</script>" + strings.Replace(state, "Total Customers by County", "Total&nbsp;Customers<br>by County", 1)
	c, _ := mock(t, page, strings.Replace(county+county, "</table><table>", "", 1))
	towns, err := c.Outage.Towns("Fable")
	if err != nil || len(towns) != 2 {
		t.Errorf("valid rows lost: %v", err)
	}
	c, _ = mock(t, state, county, strings.Replace(town, "<td></td><td>1", "<td>7</td><td>0", 1))
	towns, err = c.Outage.Towns("Fable")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := towns[0].Streets(); err == nil {
		t.Error("accepted shifted street counts")
	}
}
