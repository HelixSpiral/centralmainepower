package outage

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"

	"golang.org/x/net/html"
)

// Town is a municipality in a county report.
type Town struct {
	Name string
	Outage
	client *Client
	link   string
}

// Street is one row of a town report. EstimatedRestoration may be blank.
type Street struct {
	Name, WithoutPower, EstimatedRestoration string
}

// Towns follows the selected county link from a fresh statewide report.
func (c Client) Towns(county string) ([]Town, error) {
	county = strings.TrimSpace(county)
	if county == "" {
		return nil, fmt.Errorf("empty county")
	}
	rows, err := c.rows(c.url, "County")
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	var selected *row
	for i, r := range rows {
		if strings.EqualFold(r.cells[0], county) {
			if selected != nil {
				return nil, fmt.Errorf("ambiguous county")
			}
			selected = &rows[i]
		}
	}
	if selected == nil {
		return nil, fmt.Errorf("county not listed")
	}
	if selected.cells[2] == "0" {
		return nil, nil
	}
	rows, err = c.rows(selected.link, "Municipality/Township")
	if err != nil {
		return nil, err
	}
	var towns []Town
	for _, r := range rows {
		towns = append(towns, Town{Name: r.cells[0], Outage: Outage{Total: r.cells[1], WithoutPower: r.cells[2]}, client: &c, link: r.link})
	}
	return towns, nil
}

// Streets follows this town's report link without requesting other towns.
func (t Town) Streets() ([]Street, error) {
	if t.client == nil {
		return nil, fmt.Errorf("invalid town")
	}
	if t.link == "" {
		return nil, nil
	}
	rows, err := t.client.rows(t.link, "Street")
	if err != nil {
		return nil, err
	}
	var streets []Street
	for _, r := range rows {
		streets = append(streets, Street{r.cells[0], r.cells[2], r.cells[3]})
	}
	return streets, nil
}

type row struct {
	cells [4]string
	link  string
}

var count = regexp.MustCompile(`^([0-9]+|[0-9]{1,3}(,[0-9]{3})+)$`)

func (c Client) rows(raw, level string) ([]row, error) {
	req, err := http.NewRequest(http.MethodGet, raw, nil)
	if err != nil {
		return nil, err
	}
	req.Header = c.reqHeaders.Clone()
	// Limit each level to one request without changing the caller's redirect policy.
	client := *c.client
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s report: %w", level, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s report: HTTP %d", level, resp.StatusCode)
	}
	return parseRows(resp.Body, req.URL, level)
}

func visible(n *html.Node) bool {
	for p := n.Parent; p != nil; p = p.Parent {
		switch p.Data {
		case "script", "style", "head", "template":
			return false
		}
		for _, a := range p.Attr {
			if a.Key == "hidden" {
				return false
			}
		}
	}
	return true
}

func cellText(n *html.Node) string {
	var parts []string
	for child := range n.Descendants() {
		if child.Type == html.TextNode && (n.Type != html.DocumentNode || visible(child)) {
			parts = append(parts, child.Data)
		}
	}
	return strings.Join(strings.Fields(strings.Join(parts, " ")), " ")
}

func reportLink(cell *html.Node, base *url.URL) (string, error) {
	for a := range cell.Descendants() {
		if a.Type != html.ElementNode || a.Data != "a" {
			continue
		}
		for _, attr := range a.Attr {
			if attr.Key != "href" {
				continue
			}
			u, err := base.Parse(attr.Val)
			if err != nil || u.Scheme != base.Scheme || u.Host != base.Host || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
				return "", fmt.Errorf("invalid report origin or parameters")
			}
			if path.Dir(u.Path) != path.Dir(base.Path) || path.Clean(u.Path) != u.Path || !strings.HasSuffix(u.Path, ".html") || u.Path == base.Path || strings.ContainsAny(u.Path, "%\\") {
				return "", fmt.Errorf("invalid report link")
			}
			return u.String(), nil
		}
	}
	return "", nil
}

func matchesHeader(cells []*html.Node, level string) bool {
	if len(cells) < 3 || cellText(cells[2]) != "Customers Without Power" {
		return false
	}
	switch level {
	case "Street":
		return len(cells) == 4 && cellText(cells[1]) == "" && cellText(cells[3]) == "Estimated Restoration"
	case "County", "Municipality/Township":
		return len(cells) == 3 && cellText(cells[1]) == "Total Customers by "+level
	default:
		return false
	}
}

func parseRows(body io.Reader, base *url.URL, level string) ([]row, error) {
	doc, err := html.Parse(body)
	if err != nil {
		return nil, err
	}
	var rows []row
	seen := make(map[row]bool)
	for table := range doc.Descendants() {
		if table.Type != html.ElementNode || table.Data != "table" {
			continue
		}
		width := 3
		if level == "Street" {
			width = 4
		}
		active := false
		for tr := range table.Descendants() {
			if tr.Type != html.ElementNode || tr.Data != "tr" {
				continue
			}
			var cells []*html.Node
			for n := range tr.ChildNodes() {
				if n.Type == html.ElementNode && (n.Data == "th" || n.Data == "td") {
					cells = append(cells, n)
				}
			}
			if len(cells) == 0 {
				continue
			}
			name := cellText(cells[0])
			if strings.EqualFold(name, "Total") {
				continue
			}
			if strings.EqualFold(name, level) || len(cells) == width && cells[0].Data == "th" {
				if !strings.EqualFold(name, level) || !matchesHeader(cells, level) {
					return nil, fmt.Errorf("unexpected %s header", level)
				}
				active = true
				continue
			}
			if !active {
				return nil, fmt.Errorf("missing %s header", level)
			}
			if name == "" || len(cells) != width {
				return nil, fmt.Errorf("unexpected %s row", level)
			}
			var r row
			for i, n := range cells {
				r.cells[i] = cellText(n)
			}
			if level == "Street" && r.cells[1] != "" {
				return nil, fmt.Errorf("unexpected street spacer")
			}
			if !count.MatchString(r.cells[2]) || level != "Street" && !count.MatchString(r.cells[1]) {
				return nil, fmt.Errorf("invalid %s counts", level)
			}
			if level != "Street" {
				r.link, err = reportLink(cells[0], base)
				if err != nil {
					return nil, err
				}
				if r.cells[2] == "0" {
					r.link = ""
				} else if r.link == "" {
					return nil, fmt.Errorf("missing %s link", level)
				}
			}
			if !seen[r] {
				rows = append(rows, r)
				seen[r] = true
			}
		}
	}
	if len(rows) == 0 && strings.Contains(cellText(doc), "No reported electricity outages are in our system.") {
		return nil, nil
	}
	if len(rows) == 0 {
		return nil, fmt.Errorf("unexpected %s report format", level)
	}
	return rows, nil
}
