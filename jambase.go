package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/navidrome/navidrome/plugins/pdk/go/host"
)

const (
	apiBase      = "https://api.data.jambase.com/v3"
	userAgent    = "NavidromeLiveGigs/" + pluginVersion
	callGapMs    = 1000
	pageSize     = 100
	maxPages     = 10
	keyBudget    = "lg:budget"
	defaultLimit = 900
	maxLimit     = 1000 // JamBase's free plan charges for every request after this
)

var (
	errNotFound = errors.New("not found on JamBase")
	errKey      = errors.New("JamBase refused the API key")
	errBudget   = errors.New("monthly lookup limit reached")
)

// Swapped in tests so they run without waiting.
var (
	nowFn   = time.Now
	sleepFn = time.Sleep
)

// budget is this month's request count. Every request is counted before it is sent, so the limit
// holds even if an answer never arrives.
type budget struct {
	PeriodStart string `json:"start"`
	PeriodEnd   string `json:"end"`
	Used        int    `json:"used"`
	Limit       int    `json:"limit"`
}

func (b budget) left() int { return max(b.Limit-b.Used, 0) }

func (b budget) daysLeft(now time.Time) int {
	end, err := parseTime(b.PeriodEnd)
	if err != nil {
		return 30
	}
	return min(max(int(math.Ceil(end.Sub(now).Hours()/24)), 1), 31)
}

func parseTime(s string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	if len(s) < 10 {
		return time.Time{}, errors.New("no date")
	}
	return time.Parse("2006-01-02", s[:10])
}

func loadBudget() budget {
	var b budget
	_ = loadJSON(keyBudget, &b)
	return b
}

// refreshBudget asks JamBase how much of the month's quota is used. That request is free.
func refreshBudget() (budget, error) {
	var q struct {
		Quota       *int   `json:"quota"`
		UsedCalls   int    `json:"usedCalls"`
		PeriodStart string `json:"periodStart"`
		PeriodEnd   string `json:"periodEnd"`
	}
	if err := get("/quota", nil, false, &q); err != nil {
		return budget{}, err
	}
	b := budget{PeriodStart: q.PeriodStart, PeriodEnd: q.PeriodEnd, Used: q.UsedCalls,
		Limit: min(max(int(configInt("monthlyLimit", defaultLimit)), 0), maxLimit)}
	if q.Quota != nil {
		b.Limit = min(b.Limit, *q.Quota)
	}
	// JamBase's count can lag behind; never go back within a month.
	if old := loadBudget(); old.PeriodStart == b.PeriodStart {
		b.Used = max(b.Used, old.Used)
	}
	return b, saveJSON(keyBudget, b)
}

func spend() error {
	b := loadBudget()
	if b.left() <= 0 {
		return errBudget
	}
	b.Used++
	return saveJSON(keyBudget, b) // if it can't be counted, it isn't sent
}

// get calls JamBase and decodes the answer. Busy answers are retried twice; each try counts.
func get(path string, q url.Values, counted bool, out any) error {
	uri := apiBase + path
	if len(q) > 0 {
		uri += "?" + q.Encode()
	}
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			sleepFn(time.Duration(attempt*10) * time.Second)
		}
		if counted {
			if err := spend(); err != nil {
				return err
			}
		}
		resp, err := host.HTTPSend(host.HTTPRequest{
			Method: "GET", URL: uri, TimeoutMs: 30_000,
			Headers: map[string]string{"Authorization": "Bearer " + apiKey(), "User-Agent": userAgent, "Accept": "application/json"},
		})
		if err != nil {
			lastErr = errors.New("JamBase could not be reached")
			continue
		}
		switch {
		case resp.StatusCode == 200:
			if err := json.Unmarshal(resp.Body, out); err != nil {
				return fmt.Errorf("reading JamBase's answer: %w", err)
			}
			return nil
		case resp.StatusCode == 401 || resp.StatusCode == 403:
			return errKey
		case resp.StatusCode == 404, resp.StatusCode == 400 && strings.Contains(string(resp.Body), "identifier_invalid"):
			return errNotFound
		case resp.StatusCode == 429 || resp.StatusCode >= 500:
			lastErr = fmt.Errorf("JamBase answered HTTP %d", resp.StatusCode)
		default:
			return fmt.Errorf("JamBase answered HTTP %d", resp.StatusCode)
		}
	}
	return lastErr
}

type jamEvent struct {
	Type       string `json:"@type"`
	Identifier string `json:"identifier"`
	Name       string `json:"name"`
	URL        string `json:"url"`
	Status     string `json:"eventStatus"`
	Deleted    string `json:"deletionStatus"`
	StartDate  string `json:"startDate"`
	EndDate    string `json:"endDate"`
	Location   struct {
		Name    string `json:"name"`
		Address struct {
			City    string          `json:"addressLocality"`
			Region  json.RawMessage `json:"addressRegion"`
			Country json.RawMessage `json:"addressCountry"`
		} `json:"address"`
		Geo struct {
			Lat float64 `json:"latitude"`
			Lon float64 `json:"longitude"`
		} `json:"geo"`
	} `json:"location"`
	Offers []struct {
		URL      string `json:"url"`
		Category string `json:"category"`
	} `json:"offers"`
	Performer []struct {
		Identifier string `json:"identifier"`
	} `json:"performer"`
}

// place reads a region or country, which JamBase sends as an object (or, for cities, as a code).
func place(raw json.RawMessage) (code, name string) {
	if json.Unmarshal(raw, &code) == nil {
		return code, code
	}
	var o struct {
		Identifier string `json:"identifier"`
		Name       string `json:"name"`
	}
	_ = json.Unmarshal(raw, &o)
	return o.Identifier, o.Name
}

// toGig turns a JamBase event into the stored form. Cancelled and removed events are dropped.
func toGig(e jamEvent) (gig, bool) {
	if len(e.StartDate) < 10 || e.Identifier == "" || e.Status == "cancelled" || e.Deleted != "" {
		return gig{}, false
	}
	country, countryName := place(e.Location.Address.Country)
	_, region := place(e.Location.Address.Region)
	g := gig{ID: e.Identifier, Date: e.StartDate[:10], Venue: e.Location.Name, City: e.Location.Address.City,
		Region: region, Country: country, CountryName: countryName,
		Lat: round4(e.Location.Geo.Lat), Lon: round4(e.Location.Geo.Lon), EventURL: e.URL}
	if len(e.StartDate) >= 16 && e.StartDate[11:16] != "00:00" {
		g.Time = e.StartDate[11:16]
	}
	if e.Type == "Festival" {
		g.Festival = e.Name
	}
	if len(e.EndDate) >= 10 && e.EndDate[:10] > g.Date {
		g.EndDate = e.EndDate[:10]
	}
	if e.Status == "postponed" || e.Status == "rescheduled" {
		g.Status = e.Status
	}
	for _, o := range e.Offers {
		if o.Category == "ticketingLinkPrimary" && o.URL != "" {
			g.TicketURL = o.URL
			break
		}
	}
	return g, true
}

func round4(f float64) float64 { return math.Round(f*1e4) / 1e4 }

// fetchArtist finds an artist by MusicBrainz ID and returns their JamBase ID and upcoming gigs.
func fetchArtist(mbid string) (string, []gig, error) {
	var r struct {
		Artist struct {
			Identifier string     `json:"identifier"`
			Events     []jamEvent `json:"events"`
		} `json:"artist"`
	}
	err := get("/artists/id/musicbrainz:"+mbid, url.Values{"expandUpcomingEvents": {"true"}, "excludeEventPerformers": {"true"}}, true, &r)
	if err != nil {
		return "", nil, err
	}
	if !strings.HasPrefix(r.Artist.Identifier, "jambase:") {
		return "", nil, errNotFound
	}
	var gigs []gig
	for _, e := range r.Artist.Events {
		if g, ok := toGig(e); ok {
			gigs = append(gigs, g)
		}
	}
	return r.Artist.Identifier, gigs, nil
}

// fetchGigs reads the upcoming gigs of several artists at once and sorts them by JamBase artist ID.
func fetchGigs(jamIDs []string) (map[string][]gig, int, error) {
	out := map[string][]gig{}
	wanted := map[string]bool{}
	for _, id := range jamIDs {
		wanted[id] = true
	}
	start := loadBudget().Used
	calls := func() int { return loadBudget().Used - start }
	for page := 1; page <= maxPages; page++ {
		var r struct {
			Pagination struct {
				TotalPages int `json:"totalPages"`
			} `json:"pagination"`
			Events []jamEvent `json:"events"`
		}
		if page > 1 {
			sleepFn(callGapMs * time.Millisecond)
		}
		q := url.Values{"artistId": {strings.Join(jamIDs, "|")}, "perPage": {strconv.Itoa(pageSize)}, "page": {strconv.Itoa(page)}}
		if err := get("/events", q, true, &r); err != nil {
			return nil, calls(), err
		}
		for _, e := range r.Events {
			g, ok := toGig(e)
			if !ok {
				continue
			}
			for _, p := range e.Performer {
				if wanted[p.Identifier] {
					out[p.Identifier] = append(out[p.Identifier], g)
				}
			}
		}
		if page >= r.Pagination.TotalPages {
			break
		}
	}
	return out, calls(), nil
}

// findCity looks up a city's position. With several of the same name, the busiest one wins.
func findCity(name, country string) (lat, lon float64, found bool, err error) {
	var r struct {
		Cities []struct {
			Name string `json:"name"`
			Geo  struct {
				Lat float64 `json:"latitude"`
				Lon float64 `json:"longitude"`
			} `json:"geo"`
			Upcoming int `json:"x-numUpcomingEvents"`
		} `json:"cities"`
	}
	q := url.Values{"geoCityName": {name}, "perPage": {"50"}}
	if country != "" {
		q.Set("geoCountryIso2", country)
	}
	if err = get("/geographies/cities", q, true, &r); err != nil {
		if errors.Is(err, errNotFound) {
			err = nil
		}
		return
	}
	best := -1
	for _, c := range r.Cities {
		if strings.EqualFold(strings.TrimSpace(c.Name), name) && c.Upcoming > best && (c.Geo.Lat != 0 || c.Geo.Lon != 0) {
			lat, lon, found, best = round4(c.Geo.Lat), round4(c.Geo.Lon), true, c.Upcoming
		}
	}
	return
}

// validMBID reports whether s looks like a MusicBrainz ID, so it is safe to put in a URL.
func validMBID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, r := range s {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if r != '-' {
				return false
			}
		} else if !strings.ContainsRune("0123456789abcdefABCDEF", r) {
			return false
		}
	}
	return true
}
