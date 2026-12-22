package main

import (
	"io"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/navidrome/navidrome/plugins/pdk/go/host"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// TestLiveJamBase runs the real lookups. Set JBD_API_KEY to run it; it uses about five lookups.
func TestLiveJamBase(t *testing.T) {
	key := os.Getenv("JBD_API_KEY")
	if key == "" {
		t.Skip("set JBD_API_KEY to call JamBase")
	}
	f := newFakeServer(t)
	f.config["apiKey"] = key
	nowFn, sleepFn = time.Now, time.Sleep
	dyn(host.HTTPMock.On("Send", mock.Anything), func(a mock.Arguments) mock.Arguments {
		r := a.Get(0).(host.HTTPRequest)
		req, _ := http.NewRequest(r.Method, r.URL, nil)
		for k, v := range r.Headers {
			req.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return mock.Arguments{nil, err}
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return mock.Arguments{&host.HTTPResponse{StatusCode: int32(resp.StatusCode), Body: body}, nil}
	})
	host.HTTPMock.ExpectedCalls = host.HTTPMock.ExpectedCalls[len(host.HTTPMock.ExpectedCalls)-1:]

	b, err := refreshBudget()
	require.NoError(t, err)
	require.Positive(t, b.Limit)
	t.Logf("used %d of %d, %d days left", b.Used, b.Limit, b.daysLeft(nowFn()))

	// Metallica and Iron Maiden: always touring, or close to it.
	a, gigsA, err := fetchArtist("65f4f0c5-ef9e-490c-aee3-909e7ae6b2ab")
	require.NoError(t, err)
	m, gigsM, err := fetchArtist("ca891d65-d9b0-4258-89f7-e6ba29d83767")
	require.NoError(t, err)
	t.Logf("alone: %s %d, %s %d", a, len(gigsA), m, len(gigsM))
	both, calls, err := fetchGigs([]string{a, m})
	require.NoError(t, err)
	t.Logf("together in %d requests: %d, %d", calls, len(both[a]), len(both[m]))
	require.Len(t, both[a], len(gigsA))
	require.Len(t, both[m], len(gigsM))
	for _, g := range append(gigsA, gigsM...) {
		require.Len(t, g.Date, 10)
		require.Len(t, g.Country, 2)
		require.NotEmpty(t, g.CountryName)
	}
	if len(gigsA) > 0 {
		t.Logf("%+v", gigsA[0])
	}

	_, _, err = fetchArtist("00000000-0000-4000-8000-000000000000")
	require.ErrorIs(t, err, errNotFound)
	lat, lon, found, err := findCity("Melbourne", "AU")
	require.NoError(t, err)
	require.True(t, found)
	require.InDelta(t, -37.8, lat, 0.2)
	require.InDelta(t, 145, lon, 0.2)
}
