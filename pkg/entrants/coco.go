package entrants

import (
	"bytes"
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/PuerkitoBio/goquery"
)

var (
	baxterEmbed    = regexp.MustCompile(`https://baxter\.cocoscrabble\.org/tournaments/([A-Za-z0-9_-]+)/division/`)
	baxterDivision = regexp.MustCompile(`/division/([A-Za-z0-9_-]+)/`)
)

// coco reads a tournament of CoCo's site, whose page shows the entrants list
// of its tournament software, Baxter.
func (c *Client) coco(ctx context.Context, name string) (*Event, error) {
	b, err := c.get(ctx, c.sites.CoCo+"/tournaments/"+name)
	if err != nil {
		return nil, err
	}
	m := baxterEmbed.FindSubmatch(b)
	if m == nil {
		return nil, fmt.Errorf("that page has no entrants list yet")
	}
	ev, err := c.baxter(ctx, string(m[1]))
	if err != nil {
		return nil, err
	}
	ev.Source = "https://www.cocoscrabble.org/tournaments/" + name
	return ev, nil
}

func (c *Client) baxter(ctx context.Context, name string) (*Event, error) {
	base := "/tournaments/" + name + "/"
	doc, err := c.document(ctx, c.sites.Baxter+base)
	if err != nil {
		return nil, err
	}
	title, _, _ := strings.Cut(doc.Find("title").First().Text(), " - Baxter")

	slugs := []string{}
	names := map[string]string{}
	doc.Find("a[href]").Each(func(_ int, a *goquery.Selection) {
		href, _ := a.Attr("href")
		if !strings.HasPrefix(href, base) {
			return
		}
		m := baxterDivision.FindStringSubmatch(href)
		if m == nil {
			return
		}
		if _, seen := names[m[1]]; !seen && len(slugs) < maxDivisions {
			slugs = append(slugs, m[1])
			names[m[1]] = cleanName(a.Text())
		}
	})

	l := List{URL: "https://baxter.cocoscrabble.org" + base, Lexicon: "CSW", Suggested: true}
	for _, s := range slugs {
		d, err := c.document(ctx, c.sites.Baxter+base+"division/"+s+"/entrants/embed/")
		if err != nil {
			return nil, err
		}
		div := Division{Name: names[s]}
		// A row is a number, a name and a rating.
		d.Find("tr").Each(func(_ int, tr *goquery.Selection) {
			td := tr.Find("td")
			if td.Length() < 3 || !td.First().HasClass("entrant-number") {
				return
			}
			if n := cleanName(td.Eq(1).Text()); n != "" {
				div.Players = append(div.Players, Player{Name: n, Rating: parseRating(td.Eq(2).Text()), Key: nameKey(n)})
			}
		})
		if len(div.Players) > 0 {
			l.Divisions = append(l.Divisions, div)
		}
	}
	return &Event{Source: l.URL, Name: cleanName(title), Lists: []List{l}}, nil
}

func (c *Client) document(ctx context.Context, addr string) (*goquery.Document, error) {
	b, err := c.get(ctx, addr)
	if err != nil {
		return nil, err
	}
	return goquery.NewDocumentFromReader(bytes.NewReader(b))
}
