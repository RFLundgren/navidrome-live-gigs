package main

import (
	"sort"
	"strings"
	"time"
)

const (
	payloadVersion = 1
	maxGigs        = 2000 // keeps the results small enough for a phone; the furthest-off gigs go first
)

// gig is one concert or festival, as stored and as published.
type gig struct {
	ID          string      `json:"id"`
	Date        string      `json:"date"` // local date at the venue, YYYY-MM-DD
	EndDate     string      `json:"endDate,omitempty"`
	Time        string      `json:"time,omitempty"` // local start time, HH:MM
	Festival    string      `json:"festival,omitempty"`
	Venue       string      `json:"venue,omitempty"`
	City        string      `json:"city,omitempty"`
	Region      string      `json:"region,omitempty"`
	Country     string      `json:"country,omitempty"` // ISO 3166-1 alpha-2
	CountryName string      `json:"countryName,omitempty"`
	Lat         float64     `json:"lat,omitempty"`
	Lon         float64     `json:"lon,omitempty"`
	Status      string      `json:"status,omitempty"` // postponed or rescheduled
	TicketURL   string      `json:"ticketUrl,omitempty"`
	EventURL    string      `json:"eventUrl,omitempty"`
	Artists     []GigArtist `json:"artists,omitempty"` // only filled in when published
}

type GigArtist struct {
	ArtistID   string `json:"artistId"`
	ArtistName string `json:"artistName"`
	Plays      int    `json:"plays,omitempty"`
}

// artistRecord is what is stored for one library artist.
type artistRecord struct {
	ArtistID  string `json:"a"`
	Name      string `json:"n"`
	MBID      string `json:"m"`
	JamID     string `json:"j,omitempty"`
	Unknown   bool   `json:"u,omitempty"` // JamBase has no artist with this MusicBrainz ID
	Gigs      []gig  `json:"g,omitempty"`
	CheckedAt int64  `json:"at"`
}

// Payload is the JSON written to each user's Gigs-Data playlist comment. The README documents it.
type Payload struct {
	Version            int         `json:"version"`
	GeneratedAt        string      `json:"generatedAt"`
	ScanCompletedAt    string      `json:"scanCompletedAt,omitempty"`
	Problem            string      `json:"problem,omitempty"`
	Home               *Home       `json:"home,omitempty"`
	Gigs               []gig       `json:"gigs"`
	ArtistsWithoutMbid []ArtistRef `json:"artistsWithoutMbid"`
	ArtistsNotFound    []ArtistRef `json:"artistsNotFound"`
	Stats              Stats       `json:"stats"`
}

type Home struct {
	City     string  `json:"city,omitempty"`
	Country  string  `json:"country,omitempty"`
	Lat      float64 `json:"lat,omitempty"`
	Lon      float64 `json:"lon,omitempty"`
	NotFound bool    `json:"notFound,omitempty"`
}

type ArtistRef struct {
	ArtistID   string `json:"artistId"`
	ArtistName string `json:"artistName"`
}

type Stats struct {
	ArtistsChecked  int `json:"artistsChecked"`
	ArtistsWaiting  int `json:"artistsWaiting"`
	ArtistsWithGigs int `json:"artistsWithGigs"`
	LookupsUsed     int `json:"lookupsUsed"`
	LookupLimit     int `json:"lookupLimit"`
}

// buildPayload turns the stored records into one user's results: the artists they can see, one
// entry per event however many of their artists play it, soonest first. monthsAhead leaves out gigs
// further off than that; 0 keeps them all.
func buildPayload(artists []scanArtist, records map[string]artistRecord, noMbid []ArtistRef,
	visible map[string]bool, plays map[string]int, now time.Time, monthsAhead int) Payload {
	p := Payload{Version: payloadVersion, GeneratedAt: now.UTC().Format(time.RFC3339),
		Gigs: []gig{}, ArtistsWithoutMbid: []ArtistRef{}, ArtistsNotFound: []ArtistRef{}}
	// A day's grace, so a gig isn't dropped while it is still today at the venue.
	cutoff := now.UTC().AddDate(0, 0, -1).Format("2006-01-02")
	until := ""
	if monthsAhead > 0 {
		until = now.UTC().AddDate(0, monthsAhead, 0).Format("2006-01-02")
	}
	index := map[string]int{}
	for _, a := range artists {
		if !visible[a.ID] {
			continue
		}
		r, ok := records[a.ID]
		if !ok || r.MBID != a.MBID {
			p.Stats.ArtistsWaiting++
			continue
		}
		p.Stats.ArtistsChecked++
		if r.Unknown {
			p.ArtistsNotFound = append(p.ArtistsNotFound, ArtistRef{a.ID, a.Name})
			continue
		}
		has := false
		for _, g := range r.Gigs {
			if max(g.Date, g.EndDate) < cutoff || (until != "" && g.Date > until) {
				continue
			}
			has = true
			who := GigArtist{ArtistID: a.ID, ArtistName: a.Name, Plays: plays[a.ID]}
			if i, seen := index[g.ID]; seen {
				p.Gigs[i].Artists = append(p.Gigs[i].Artists, who)
				continue
			}
			g.Artists = []GigArtist{who}
			index[g.ID] = len(p.Gigs)
			p.Gigs = append(p.Gigs, g)
		}
		if has {
			p.Stats.ArtistsWithGigs++
		}
	}
	for _, a := range noMbid {
		if visible[a.ArtistID] {
			p.ArtistsWithoutMbid = append(p.ArtistsWithoutMbid, a)
		}
	}
	for i := range p.Gigs {
		as := p.Gigs[i].Artists
		sort.SliceStable(as, func(x, y int) bool { return as[x].Plays > as[y].Plays })
	}
	sort.SliceStable(p.Gigs, func(i, j int) bool {
		a, b := p.Gigs[i], p.Gigs[j]
		if a.Date != b.Date {
			return a.Date < b.Date
		}
		return strings.ToLower(a.Artists[0].ArtistName) < strings.ToLower(b.Artists[0].ArtistName)
	})
	if len(p.Gigs) > maxGigs {
		p.Gigs = p.Gigs[:maxGigs]
	}
	byName := func(s []ArtistRef) {
		sort.SliceStable(s, func(i, j int) bool { return strings.ToLower(s[i].ArtistName) < strings.ToLower(s[j].ArtistName) })
	}
	byName(p.ArtistsWithoutMbid)
	byName(p.ArtistsNotFound)
	return p
}
