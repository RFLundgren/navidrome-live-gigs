package main

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/navidrome/navidrome/plugins/pdk/go/host"
	"github.com/navidrome/navidrome/plugins/pdk/go/pdk"
	"github.com/navidrome/navidrome/plugins/pdk/go/taskworker"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

const (
	powerwolf = "11111111-1111-4111-8111-111111111111"
	majestica = "22222222-2222-4222-8222-222222222222"
	unknownA  = "33333333-3333-4333-8333-333333333333"
)

// dyn makes a mocked call compute its return values from its arguments.
func dyn(c *mock.Call, f func(args mock.Arguments) mock.Arguments) {
	c.Run(func(args mock.Arguments) { c.ReturnArguments = f(args) }).Maybe()
}

type fakeServer struct {
	t         *testing.T
	kv        map[string][]byte
	queued    [][]byte
	comments  map[string]string // user -> last playlist comment
	calls     []string
	reply     func(u *url.URL) *host.HTTPResponse // overrides the default JamBase
	quotaUsed int
	config    map[string]string
	headers   map[string]string
}

func newFakeServer(t *testing.T) *fakeServer {
	f := &fakeServer{t: t, kv: map[string][]byte{}, comments: map[string]string{}, config: map[string]string{"apiKey": "jbd_test"}}
	for _, m := range []*mock.Mock{&host.KVStoreMock.Mock, &host.SubsonicAPIMock.Mock, &host.HTTPMock.Mock,
		&host.TaskMock.Mock, &host.UsersMock.Mock, &host.ConfigMock.Mock, &host.SchedulerMock.Mock, &pdk.PDKMock.Mock} {
		m.ExpectedCalls, m.Calls = nil, nil
	}
	clock := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	nowFn = func() time.Time { clock = clock.Add(10 * time.Millisecond); return clock }
	sleepFn = func(d time.Duration) { clock = clock.Add(d) }
	t.Cleanup(func() { nowFn, sleepFn = time.Now, time.Sleep })

	pdk.PDKMock.On("Log", mock.Anything, mock.Anything).Return().Maybe()
	dyn(host.ConfigMock.On("Get", mock.Anything), func(a mock.Arguments) mock.Arguments {
		v, ok := f.config[a.String(0)]
		return mock.Arguments{v, ok}
	})
	dyn(host.ConfigMock.On("GetInt", mock.Anything), func(a mock.Arguments) mock.Arguments {
		v, err := strconv.ParseInt(f.config[a.String(0)], 10, 64)
		return mock.Arguments{v, err == nil}
	})

	dyn(host.KVStoreMock.On("Get", mock.Anything), func(a mock.Arguments) mock.Arguments {
		v, ok := f.kv[a.String(0)]
		return mock.Arguments{v, ok, nil}
	})
	dyn(host.KVStoreMock.On("Set", mock.Anything, mock.Anything), func(a mock.Arguments) mock.Arguments {
		f.kv[a.String(0)] = a.Get(1).([]byte)
		return mock.Arguments{nil}
	})
	dyn(host.KVStoreMock.On("Delete", mock.Anything), func(a mock.Arguments) mock.Arguments {
		delete(f.kv, a.String(0))
		return mock.Arguments{nil}
	})
	dyn(host.KVStoreMock.On("List", mock.Anything), func(a mock.Arguments) mock.Arguments {
		var keys []string
		for k := range f.kv {
			if strings.HasPrefix(k, a.String(0)) {
				keys = append(keys, k)
			}
		}
		return mock.Arguments{keys, nil}
	})
	dyn(host.KVStoreMock.On("GetMany", mock.Anything), func(a mock.Arguments) mock.Arguments {
		out := map[string][]byte{}
		for _, k := range a.Get(0).([]string) {
			if v, ok := f.kv[k]; ok {
				out[k] = v
			}
		}
		return mock.Arguments{out, nil}
	})

	host.UsersMock.On("GetAdmins").Return([]host.User{{UserName: "admin", IsAdmin: true}}, nil).Maybe()
	host.UsersMock.On("GetUsers").Return([]host.User{{UserName: "admin"}, {UserName: "bob"}}, nil).Maybe()
	host.TaskMock.On("ClearQueue", queueName).Return(int64(0), nil).Maybe()
	host.TaskMock.On("CreateQueue", mock.Anything, mock.Anything).Return(nil).Maybe()
	dyn(host.TaskMock.On("Enqueue", queueName, mock.Anything), func(a mock.Arguments) mock.Arguments {
		f.queued = append(f.queued, a.Get(1).([]byte))
		return mock.Arguments{fmt.Sprintf("t%d", len(f.queued)), nil}
	})

	dyn(host.SubsonicAPIMock.On("Call", mock.Anything), func(a mock.Arguments) mock.Arguments {
		return mock.Arguments{f.subsonic(a.String(0)), nil}
	})
	dyn(host.HTTPMock.On("Send", mock.Anything), func(a mock.Arguments) mock.Arguments {
		req := a.Get(0).(host.HTTPRequest)
		f.headers = req.Headers
		return mock.Arguments{f.jambase(req.URL), nil}
	})
	return f
}

func ok(body string) string {
	if body == "" {
		return `{"subsonic-response":{"status":"ok"}}`
	}
	return `{"subsonic-response":{"status":"ok",` + body + `}}`
}

func (f *fakeServer) subsonic(uri string) string {
	parts := strings.SplitN(uri, "?", 2)
	q, _ := url.ParseQuery(parts[1])
	user := q.Get("u")
	pw := `{"id":"a1","name":"Powerwolf","albumCount":2,"musicBrainzId":"` + powerwolf + `"}`
	switch parts[0] {
	case "getArtists":
		if user == "bob" {
			return ok(`"artists":{"index":[{"artist":[` + pw + `]}]}`)
		}
		return ok(`"artists":{"index":[{"artist":[
			{"id":"a0","name":"Air","albumCount":3},
			{"id":"a2","name":"Majestica","albumCount":1,"musicBrainzId":"` + majestica + `; ` + unknownA + `"},
			{"id":"a3","name":"Local Band","albumCount":1,"musicBrainzId":"` + unknownA + `"},
			` + pw + `,
			{"id":"a4","name":"Various Artists","albumCount":9,"musicBrainzId":"` + variousArtistsMBID + `"}]}]}`)
	case "getAlbumList2":
		return ok(`"albumList2":{"album":[{"artistId":"a1","playCount":7},{"artistId":"a1","playCount":3}]}`)
	case "getPlaylists":
		return ok(`"playlists":{}`)
	case "createPlaylist":
		return ok(`"playlist":{"id":"pl-` + user + `"}`)
	case "updatePlaylist":
		f.comments[user] = q.Get("comment")
		return ok("")
	}
	return `{"subsonic-response":{"status":"failed","error":{"code":0,"message":"unexpected ` + parts[0] + `"}}}`
}

func event(id, typ, name, date, status string, performers ...string) string {
	var ps []string
	for _, p := range performers {
		ps = append(ps, `{"identifier":"`+p+`"}`)
	}
	return `{"@type":"` + typ + `","identifier":"jambase:` + id + `","name":"` + name + `","url":"https://www.jambase.com/show/` + id + `",
		"eventStatus":"` + status + `","startDate":"` + date + `","endDate":"` + date[:10] + `",
		"location":{"name":"Forum","address":{"addressLocality":"Melbourne","addressRegion":{"identifier":"AU-VIC","name":"Victoria"},
		"addressCountry":{"identifier":"AU","name":"Australia"}},"geo":{"latitude":-37.81651,"longitude":144.96948}},
		"offers":[{"category":"ticketingLinkSecondary","url":"https://resale.example/x"},{"category":"ticketingLinkPrimary","url":"https://tickets.example/` + id + `?a=1&b=2"}],
		"performer":[` + strings.Join(ps, ",") + `]}`
}

func reply(code int32, body string) *host.HTTPResponse {
	return &host.HTTPResponse{StatusCode: code, Body: []byte(body)}
}

func (f *fakeServer) jambase(raw string) *host.HTTPResponse {
	u, _ := url.Parse(raw)
	f.calls = append(f.calls, u.Path)
	if u.Path == "/v3/quota" {
		return reply(200, fmt.Sprintf(`{"plan":"developer","quota":1000,"usedCalls":%d,"periodStart":"2026-12-01T00:00:00Z","periodEnd":"2026-12-31T23:59:59Z"}`, f.quotaUsed))
	}
	if f.reply != nil {
		if r := f.reply(u); r != nil {
			return r
		}
	}
	shared := event("s1", "Concert", "Powerwolf", "2027-01-15T19:30:00", "scheduled", "jambase:1", "jambase:2")
	fest := event("f1", "Festival", "Big Fest", "2027-06-10", "rescheduled", "jambase:1", "jambase:9")
	off := event("c1", "Concert", "Powerwolf", "2027-02-01T20:00:00", "cancelled", "jambase:1")
	switch u.Path {
	case "/v3/artists/id/musicbrainz:" + powerwolf:
		return reply(200, `{"artist":{"identifier":"jambase:1","events":[`+shared+`,`+fest+`,`+off+`]}}`)
	case "/v3/artists/id/musicbrainz:" + majestica:
		return reply(200, `{"artist":{"identifier":"jambase:2","events":[`+shared+`]}}`)
	case "/v3/geographies/cities":
		return reply(200, `{"cities":[{"name":"Melbourne","geo":{"latitude":1,"longitude":2},"x-numUpcomingEvents":1},{"name":"Melbourne","geo":{"latitude":-37.82,"longitude":144.975},"x-numUpcomingEvents":192}]}`)
	case "/v3/events":
		if u.Query().Get("page") == "1" {
			return reply(200, `{"pagination":{"totalPages":2},"events":[`+shared+`]}`)
		}
		return reply(200, `{"pagination":{"totalPages":2},"events":[`+event("n1", "Concert", "Majestica", "2027-03-01T20:00:00", "scheduled", "jambase:2")+`]}`)
	}
	return reply(400, `{"success":false,"errors":[{"code":"identifier_invalid"}]}`)
}

func (f *fakeServer) runQueue(t *testing.T) {
	for len(f.queued) > 0 {
		j := f.queued[0]
		f.queued = f.queued[1:]
		_, err := (&plugin{}).OnTaskExecute(taskworker.TaskExecuteRequest{QueueName: queueName, Payload: j})
		require.NoError(t, err)
	}
}

func (f *fakeServer) scan(t *testing.T, force bool) scanResult {
	r, err := startScan(force)
	require.NoError(t, err)
	f.runQueue(t)
	return r
}

func (f *fakeServer) payload(t *testing.T, user string) Payload {
	var p Payload
	require.NoError(t, json.Unmarshal([]byte(f.comments[user]), &p), f.comments[user])
	return p
}

func skip(d time.Duration) { sleepFn(d) }

func TestFirstCheck(t *testing.T) {
	f := newFakeServer(t)
	f.config["homeCity"], f.config["homeCountry"] = "Melbourne", "au"
	f.scan(t, false)

	require.Equal(t, "Bearer jbd_test", f.headers["Authorization"])
	// Most-played artist first.
	require.Equal(t, "/v3/artists/id/musicbrainz:"+powerwolf, f.calls[1])

	p := f.payload(t, "admin")
	require.Len(t, p.Gigs, 2) // the shared show once, the festival; not the cancelled show
	g := p.Gigs[0]
	require.Equal(t, []GigArtist{{"a1", "Powerwolf", 10}, {"a2", "Majestica", 0}}, g.Artists)
	require.Equal(t, "2027-01-15 19:30 Forum Melbourne Victoria AU Australia",
		strings.Join([]string{g.Date, g.Time, g.Venue, g.City, g.Region, g.Country, g.CountryName}, " "))
	require.Equal(t, "https://tickets.example/s1?a=1&b=2", g.TicketURL) // exactly as JamBase sent it
	require.Empty(t, g.Status)
	require.Equal(t, "Big Fest", p.Gigs[1].Festival)
	require.Equal(t, "rescheduled", p.Gigs[1].Status)
	require.Empty(t, p.Gigs[1].Time)
	require.Equal(t, []ArtistRef{{"a3", "Local Band"}}, p.ArtistsNotFound)
	require.Equal(t, []ArtistRef{{"a0", "Air"}}, p.ArtistsWithoutMbid)
	require.Equal(t, &Home{City: "Melbourne", Country: "AU", Lat: -37.82, Lon: 144.975}, p.Home)
	require.Equal(t, 4, p.Stats.LookupsUsed) // three artists and the city
	require.Empty(t, p.Problem)

	bob := f.payload(t, "bob")
	require.Equal(t, []GigArtist{{"a1", "Powerwolf", 10}}, bob.Gigs[0].Artists)
	require.Empty(t, bob.ArtistsNotFound)
	require.NotContains(t, f.comments["admin"], "jbd_") // the key never leaves the plugin
}

func TestDailyRefreshIsBatched(t *testing.T) {
	f := newFakeServer(t)
	f.scan(t, false)
	n := len(f.calls)
	f.scan(t, false) // straight after: nothing is due
	require.Equal(t, []string{"/v3/quota"}, f.calls[n:])

	skip(24 * time.Hour)
	n = len(f.calls)
	f.scan(t, false)
	require.Equal(t, []string{"/v3/quota", "/v3/events", "/v3/events"}, f.calls[n:]) // two pages for everyone, no artist lookups
	p := f.payload(t, "admin")
	require.Len(t, p.Gigs, 2) // the festival is gone, Majestica's new show is in
	require.Equal(t, "jambase:n1", p.Gigs[1].ID)
	require.Equal(t, 2, loadState().RefreshCost)
}

func TestNeverPassesTheLimit(t *testing.T) {
	f := newFakeServer(t)
	f.config["monthlyLimit"] = "5000" // more than the free plan: held to 1000
	f.quotaUsed = 999
	f.reply = func(*url.URL) *host.HTTPResponse { return reply(503, "") } // every try counts
	f.scan(t, true)
	require.LessOrEqual(t, loadBudget().Used, 1000)
	require.Equal(t, 1000, loadBudget().Limit)

	// Used up part-way through: the rest makes no requests at all.
	f = newFakeServer(t)
	f.scan(t, false)
	skip(24 * time.Hour)
	_, err := startScan(true)
	require.NoError(t, err)
	b := loadBudget()
	b.Used = b.Limit
	require.NoError(t, saveJSON(keyBudget, b))
	n := len(f.calls)
	f.runQueue(t)
	require.Len(t, f.calls, n)
	p := f.payload(t, "admin")
	require.Equal(t, problemLimit, p.Problem)
	require.Len(t, p.Gigs, 2) // earlier results are kept
}

func TestNewArtistsWaitForRoom(t *testing.T) {
	f := newFakeServer(t)
	f.config["monthlyLimit"] = "50"
	f.quotaUsed = 45 // 10 days left: 5 kept back for refreshes, none left for new artists
	r := f.scan(t, false)
	require.Equal(t, 3, r.Waiting)
	require.Equal(t, 3, f.payload(t, "admin").Stats.ArtistsWaiting)
	require.Equal(t, []string{"/v3/quota"}, f.calls)
}

func TestFailedRefreshKeepsResults(t *testing.T) {
	f := newFakeServer(t)
	f.scan(t, false)
	skip(24 * time.Hour)
	f.reply = func(u *url.URL) *host.HTTPResponse {
		if u.Query().Get("page") == "2" {
			return reply(503, "")
		}
		return nil
	}
	f.scan(t, false)
	require.Len(t, f.payload(t, "admin").Gigs, 2)
	require.Equal(t, "Big Fest", f.payload(t, "admin").Gigs[1].Festival)
}

func TestRefusedKey(t *testing.T) {
	f := newFakeServer(t)
	f.scan(t, false)
	skip(24 * time.Hour)
	dyn(host.HTTPMock.On("Send", mock.Anything), func(mock.Arguments) mock.Arguments {
		return mock.Arguments{reply(401, ""), nil}
	})
	host.HTTPMock.ExpectedCalls = host.HTTPMock.ExpectedCalls[len(host.HTTPMock.ExpectedCalls)-1:]
	_, err := startScan(true)
	require.ErrorContains(t, err, "refused")
	p := f.payload(t, "admin")
	require.Equal(t, problemKey, p.Problem)
	require.Len(t, p.Gigs, 2)
}

func TestNoKey(t *testing.T) {
	f := newFakeServer(t)
	f.config["apiKey"] = ""
	_, err := startScan(false)
	require.Error(t, err)
	require.Empty(t, f.calls)
	require.Empty(t, f.comments) // never set up: no playlist, so clients show nothing

	f.config["apiKey"] = "jbd_test"
	f.scan(t, false)
	f.config["apiKey"] = "" // clearing the key deletes JamBase's data
	_, err = startScan(false)
	require.Error(t, err)
	require.Empty(t, f.payload(t, "admin").Gigs)
	require.NotContains(t, f.kv, keyArtistPref+"a1")
}

func TestPastGigsDropOut(t *testing.T) {
	f := newFakeServer(t)
	f.scan(t, false)
	st := loadState()
	skip(40 * 24 * time.Hour)
	require.NoError(t, publish(st))
	require.Len(t, f.payload(t, "admin").Gigs, 1)
}

func TestMonthsAhead(t *testing.T) {
	f := newFakeServer(t)
	f.scan(t, false)
	require.Len(t, f.payload(t, "admin").Gigs, 2) // blank: everything, here 15 January and 10 June
	n, used := len(f.calls), loadBudget().Used

	rebuilt := func(months string) []gig {
		f.config["monthsAhead"] = months
		f.scan(t, false) // what saving the settings runs
		return f.payload(t, "admin").Gigs
	}
	require.Len(t, rebuilt("3"), 1)
	require.Equal(t, "2027-01-15", f.payload(t, "admin").Gigs[0].Date)
	require.Len(t, rebuilt("5"), 1) // to 22 May
	require.Len(t, rebuilt("6"), 2) // to 22 June
	require.Len(t, rebuilt("0"), 2)
	require.Len(t, rebuilt(""), 2)

	require.Equal(t, used, loadBudget().Used) // no lookups, only the free quota question
	for _, c := range f.calls[n:] {
		require.Equal(t, "/v3/quota", c)
	}
}

func TestRefreshDue(t *testing.T) {
	now := time.Date(2026, 12, 22, 5, 15, 0, 0, time.UTC)
	ago := func(d int) int64 { return now.AddDate(0, 0, -d).UnixMilli() }
	require.True(t, refreshDue(0, now, 10, 100, 30))
	require.True(t, refreshDue(ago(1), now, 20, 600, 30))
	require.False(t, refreshDue(ago(1), now, 50, 600, 30)) // 50 a day would need 1500
	require.True(t, refreshDue(ago(3), now, 50, 600, 30))
	require.False(t, refreshDue(now.Add(-time.Hour).UnixMilli(), now, 1, 900, 30))
}
