package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/navidrome/navidrome/plugins/pdk/go/action"
	"github.com/navidrome/navidrome/plugins/pdk/go/host"
	"github.com/navidrome/navidrome/plugins/pdk/go/lifecycle"
	"github.com/navidrome/navidrome/plugins/pdk/go/pdk"
	"github.com/navidrome/navidrome/plugins/pdk/go/scheduler"
	"github.com/navidrome/navidrome/plugins/pdk/go/taskworker"
)

const (
	pluginVersion = "0.2.0"
	logPrefix     = "Live Gigs: "

	queueName     = "gigs"
	dailyID       = "lg:daily"
	oneTimeID     = "lg:one-time"
	actionScanNow = "scanNow"
	actionPublish = "publishNow"
	defaultCron   = "15 5 * * *" // every day at 05:15, server time

	batchSize      = 40 // artists per refresh request
	freshFor       = 20 * time.Hour
	retryUnknown   = 60 * 24 * time.Hour // ask again about artists JamBase didn't know
	staleScanAfter = 6 * time.Hour

	keyScan       = "lg:scan"
	keyArtists    = "lg:artists"
	keyNoMbid     = "lg:nombid"
	keyArtistPref = "lg:artist:"
	keyHome       = "lg:home"
	keyUsedKey    = "lg:haskey"

	problemKey   = "key"   // JamBase refused the API key
	problemLimit = "limit" // this month's lookups are used up
	problemNet   = "unreachable"

	variousArtistsMBID = "89ad4ac3-39f7-470e-963a-56509c546377"
)

type scanState struct {
	ID          int64  `json:"id"`
	StartedAt   int64  `json:"startedAt"`
	CompletedAt int64  `json:"completedAt,omitempty"`
	Total       int    `json:"total"`
	Remaining   int    `json:"remaining"`
	Problem     string `json:"problem,omitempty"`
	RefreshedAt int64  `json:"refreshedAt,omitempty"` // last time the known artists were refreshed
	RefreshCost int    `json:"refreshCost,omitempty"` // requests that refresh took
}

func (s scanState) running(now time.Time) bool {
	return s.ID != 0 && s.CompletedAt == 0 && now.Sub(time.UnixMilli(s.StartedAt)) < staleScanAfter
}

type scanArtist struct {
	ID   string `json:"i"`
	Name string `json:"n"`
	MBID string `json:"m"`
}

// job is one background task: look one new artist up, or refresh a batch of known ones.
type job struct {
	Scan    int64       `json:"scan"`
	Artist  *scanArtist `json:"artist,omitempty"`
	Refresh []string    `json:"refresh,omitempty"` // library artist IDs
}

func init() {
	p := &plugin{}
	lifecycle.Register(p)
	scheduler.Register(p)
	taskworker.Register(p)
	action.Register(p)
}

type plugin struct{}

func (p *plugin) OnInit() error {
	if err := host.TaskCreateQueue(queueName, host.QueueConfig{
		Concurrency: 1, MaxRetries: 1, BackoffMs: 60_000, DelayMs: callGapMs,
	}); err != nil {
		pdk.Log(pdk.LogDebug, logPrefix+"queue not (re)created: "+err.Error())
	}
	cron := configString("cron", defaultCron)
	if _, err := host.SchedulerScheduleRecurring(cron, "scan", dailyID); err != nil {
		return fmt.Errorf("scheduling the daily check: %w", err)
	}
	pdk.Log(pdk.LogInfo, fmt.Sprintf(logPrefix+"version %s, daily check on cron %q", pluginVersion, cron))
	if st := loadState(); st.running(nowFn()) && apiKey() != "" && st.Problem == "" {
		return nil // a check is under way and will publish when it ends
	}
	// A scan only spends requests on what is due, so it also serves to apply changed settings.
	if _, err := host.SchedulerScheduleOneTime(20, "scan", oneTimeID); err != nil {
		pdk.Log(pdk.LogWarn, logPrefix+"could not schedule the first check: "+err.Error())
	}
	return nil
}

func (p *plugin) OnCallback(req scheduler.SchedulerCallbackRequest) error {
	if req.Payload != "scan" {
		return nil
	}
	_, err := startScan(false)
	return err
}

func (p *plugin) OnAction(req action.ActionRequest) (string, error) {
	switch req.Name {
	case actionScanNow:
		r, err := startScan(true)
		if err != nil {
			return "", err
		}
		msg := fmt.Sprintf("Checking %d artists on JamBase (%d of %d lookups used this month). "+
			"Results show in Cirque when it finishes; the server log shows progress.", r.Artists, r.Used, r.Limit)
		if r.Waiting > 0 {
			msg += fmt.Sprintf(" %d more artists wait for a later day, to stay inside the monthly limit.", r.Waiting)
		}
		return msg, nil
	case actionPublish:
		st := loadState()
		if st.CompletedAt == 0 {
			return "No finished check yet. Use Check Now first.", nil
		}
		if err := publish(st); err != nil {
			return "", err
		}
		return "Results rebuilt with the current settings.", nil
	}
	return "", fmt.Errorf("unknown action %q", req.Name)
}

func (p *plugin) OnTaskExecute(req taskworker.TaskExecuteRequest) (string, error) {
	var j job
	if err := json.Unmarshal(req.Payload, &j); err != nil {
		return "", fmt.Errorf("bad task: %w", err)
	}
	st := loadState()
	if st.ID != j.Scan || st.CompletedAt != 0 {
		return "skipped: belongs to an older check", nil
	}
	if st.Problem == "" {
		var err error
		if j.Artist != nil {
			err = lookUpArtist(*j.Artist)
		} else {
			var calls int
			calls, err = refreshArtists(j.Refresh)
			st.RefreshCost += calls
		}
		switch {
		case errors.Is(err, errKey):
			st.Problem = problemKey
			pdk.Log(pdk.LogError, logPrefix+"JamBase refused the API key; check it on the plugin page")
		case errors.Is(err, errBudget):
			st.Problem = problemLimit
			pdk.Log(pdk.LogWarn, logPrefix+"the monthly lookup limit is reached; the rest waits until it resets")
		case err != nil:
			pdk.Log(pdk.LogWarn, logPrefix+err.Error()+" (keeping the previous results)")
		}
	}
	st.Remaining--
	if done := st.Total - st.Remaining; done%25 == 0 && st.Remaining > 0 {
		pdk.Log(pdk.LogInfo, fmt.Sprintf(logPrefix+"%d of %d steps done", done, st.Total))
	}
	if st.Remaining <= 0 {
		return "done, check finished", finishScan(st)
	}
	saveState(st)
	return "done", nil
}

// lookUpArtist finds a library artist on JamBase by MusicBrainz ID and stores their gigs.
func lookUpArtist(a scanArtist) error {
	rec := artistRecord{ArtistID: a.ID, Name: a.Name, MBID: a.MBID, CheckedAt: nowFn().Unix()}
	id, gigs, err := fetchArtist(a.MBID)
	switch {
	case errors.Is(err, errNotFound):
		rec.Unknown = true
	case err != nil:
		return fmt.Errorf("%s: %w", a.Name, err)
	default:
		rec.JamID, rec.Gigs = id, gigs
	}
	return saveJSON(keyArtistPref+a.ID, rec)
}

// refreshArtists replaces the gigs of up to batchSize known artists. Nothing is changed unless
// every page was read. It returns how many requests it made.
func refreshArtists(ids []string) (int, error) {
	recs := map[string]*artistRecord{} // by JamBase ID; two library artists can share one
	var order []*artistRecord
	var jamIDs []string
	for _, id := range ids {
		var r artistRecord
		if loadJSON(keyArtistPref+id, &r) != nil || r.JamID == "" {
			continue
		}
		rec := r
		rec.Gigs = nil
		order = append(order, &rec)
		if _, dup := recs[r.JamID]; !dup {
			recs[r.JamID] = &rec
			jamIDs = append(jamIDs, r.JamID)
		}
	}
	if len(jamIDs) == 0 {
		return 0, nil
	}
	byArtist, calls, err := fetchGigs(jamIDs)
	if err != nil {
		return calls, fmt.Errorf("refreshing %d artists: %w", len(jamIDs), err)
	}
	for _, rec := range order {
		rec.Gigs = byArtist[rec.JamID]
		rec.CheckedAt = nowFn().Unix()
		if err := saveJSON(keyArtistPref+rec.ArtistID, rec); err != nil {
			return calls, err
		}
	}
	return calls, nil
}

type scanResult struct{ Artists, Waiting, Used, Limit int }

// startScan works out which artists are due, within the monthly lookup limit, and queues them.
// force also refreshes artists that were checked recently.
func startScan(force bool) (scanResult, error) {
	now := nowFn()
	prev := loadState()
	if apiKey() == "" {
		forgetResults()
		return scanResult{}, errors.New("enter your JamBase API key under Configuration first")
	}
	_ = host.KVStoreSet(keyUsedKey, []byte("1"))
	if prev.running(now) && prev.Problem == "" && !force {
		pdk.Log(pdk.LogInfo, logPrefix+"a check is already running, not starting another")
		return scanResult{Artists: prev.Remaining}, nil
	}
	user := scanUser()
	if user == "" {
		return scanResult{}, errors.New("no admin user found to read the library as")
	}
	all, err := libraryArtists(user)
	if err != nil {
		return scanResult{}, fmt.Errorf("listing artists: %w", err)
	}
	if n, err := host.TaskClearQueue(queueName); err == nil && n > 0 {
		pdk.Log(pdk.LogInfo, fmt.Sprintf(logPrefix+"dropped %d steps left from an earlier check", n))
	}

	plays := artistPlays(user)
	minAlbums := int(configInt("minAlbums", 1))
	artists, noMbid := []scanArtist{}, []ArtistRef{}
	for _, a := range all {
		if a.AlbumCount < minAlbums || strings.EqualFold(a.MBID, variousArtistsMBID) {
			continue
		}
		// Navidrome can join several artist IDs with "; " or spaces; use the first.
		ids := strings.FieldsFunc(a.MBID, func(r rune) bool { return r == ';' || r == ',' || r == ' ' })
		if len(ids) == 0 || !validMBID(ids[0]) {
			noMbid = append(noMbid, ArtistRef{a.ID, a.Name})
			continue
		}
		artists = append(artists, scanArtist{ID: a.ID, Name: a.Name, MBID: strings.ToLower(ids[0])})
	}
	// Most-played first, so the monthly limit goes to the artists that matter most.
	sort.SliceStable(artists, func(i, j int) bool { return plays[artists[i].ID] > plays[artists[j].ID] })
	if err := saveJSON(keyArtists, artists); err != nil {
		return scanResult{}, err
	}
	if err := saveJSON(keyNoMbid, noMbid); err != nil {
		return scanResult{}, err
	}

	st := scanState{ID: now.UnixMilli(), StartedAt: now.UnixMilli(), RefreshedAt: prev.RefreshedAt, RefreshCost: prev.RefreshCost}
	b, err := refreshBudget()
	if err != nil {
		st.Problem = problemNet
		if errors.Is(err, errKey) {
			st.Problem = problemKey
		}
		if perr := finishScan(st); perr != nil {
			pdk.Log(pdk.LogError, logPrefix+perr.Error())
		}
		if st.Problem == problemKey {
			return scanResult{}, errors.New("JamBase refused the API key. Check it under Configuration; trial keys stop after 14 days")
		}
		return scanResult{}, fmt.Errorf("asking JamBase how many lookups are left: %w", err)
	}

	fresh, known := planArtists(artists, loadRecords(artists), now, force)
	refreshCost := prev.RefreshCost
	if min := (len(known) + batchSize - 1) / batchSize; refreshCost < min {
		refreshCost = min
	}
	left, days := b.left(), b.daysLeft(now)
	if len(known) > 0 && !force && !refreshDue(prev.RefreshedAt, now, refreshCost, left, days) {
		known = nil
	}
	if len(known) == 0 {
		refreshCost = 0
	}
	room := left - refreshCost - refreshReserve(b.Limit, days)
	waiting := 0
	if room < 0 {
		room = 0
	}
	if len(fresh) > room {
		waiting = len(fresh) - room
		fresh = fresh[:room]
	}

	var jobs []job
	for i := 0; i < len(known); i += batchSize {
		jobs = append(jobs, job{Scan: st.ID, Refresh: known[i:min(i+batchSize, len(known))]})
	}
	for i := range fresh {
		jobs = append(jobs, job{Scan: st.ID, Artist: &fresh[i]})
	}
	if len(known) > 0 {
		st.RefreshedAt, st.RefreshCost = now.UnixMilli(), 0
	}
	st.Total, st.Remaining = len(jobs), len(jobs)
	saveState(st)
	res := scanResult{Artists: len(known) + len(fresh), Waiting: waiting, Used: b.Used, Limit: b.Limit}
	pdk.Log(pdk.LogInfo, fmt.Sprintf(logPrefix+"check started: %d artists to refresh, %d new to look up, %d waiting, %d of %d lookups used this month",
		len(known), len(fresh), waiting, b.Used, b.Limit))
	if len(jobs) == 0 {
		return res, finishScan(st)
	}
	for _, j := range jobs {
		payload, _ := json.Marshal(j)
		if _, err := host.TaskEnqueue(queueName, payload); err != nil {
			return res, fmt.Errorf("queueing a step: %w", err)
		}
	}
	return res, nil
}

// planArtists splits the library into artists to look up for the first time (or again, after
// JamBase didn't know them for a while) and known ones whose gigs are due a refresh.
func planArtists(artists []scanArtist, records map[string]artistRecord, now time.Time, force bool) (fresh []scanArtist, known []string) {
	for _, a := range artists {
		r, ok := records[a.ID]
		age := now.Sub(time.Unix(r.CheckedAt, 0))
		switch {
		case !ok || r.MBID != a.MBID || (r.Unknown && age > retryUnknown):
			fresh = append(fresh, a)
		case r.JamID != "" && (force || age > freshFor):
			known = append(known, a.ID)
		}
	}
	return fresh, known
}

// refreshDue spreads the lookups left over the days left: a library that needs more requests per
// refresh than one day's share is refreshed every few days instead.
func refreshDue(last int64, now time.Time, cost, left, days int) bool {
	if last == 0 {
		return true
	}
	since := int(now.Sub(time.UnixMilli(last)).Hours()+4) / 24
	return since >= 1 && since*left >= cost*days
}

// refreshReserve is kept back from first-time lookups, so known artists stay up to date all month.
func refreshReserve(limit, days int) int { return limit * 3 * min(days, 30) / 300 }

// finishScan marks the check complete, drops artists no longer in the library and publishes.
func finishScan(st scanState) error {
	st.CompletedAt = nowFn().UnixMilli()
	st.Remaining = 0
	saveState(st)
	var artists []scanArtist
	if loadJSON(keyArtists, &artists) == nil {
		keep := map[string]bool{}
		for _, a := range artists {
			keep[keyArtistPref+a.ID] = true
		}
		if keys, err := host.KVStoreList(keyArtistPref); err == nil {
			for _, k := range keys {
				if !keep[k] {
					_ = host.KVStoreDelete(k)
				}
			}
		}
	}
	pdk.Log(pdk.LogInfo, logPrefix+"check finished")
	return publish(st)
}

// forgetResults removes everything that came from JamBase once the key has been cleared.
// Their terms ask for stored data to be deleted when an account ends.
func forgetResults() {
	if _, had, _ := host.KVStoreGet(keyUsedKey); !had {
		return
	}
	if keys, err := host.KVStoreList(keyArtistPref); err == nil {
		for _, k := range keys {
			_ = host.KVStoreDelete(k)
		}
	}
	_ = host.KVStoreDelete(keyHome)
	st := scanState{ID: nowFn().UnixMilli(), CompletedAt: nowFn().UnixMilli(), Problem: problemKey}
	saveState(st)
	if err := publish(st); err != nil {
		pdk.Log(pdk.LogWarn, logPrefix+err.Error())
		return
	}
	_ = host.KVStoreDelete(keyUsedKey)
	pdk.Log(pdk.LogInfo, logPrefix+"the API key was removed, so the stored gigs were deleted")
}

// publish builds each user's payload from the stored records and writes it to their playlist.
func publish(st scanState) error {
	var artists []scanArtist
	_ = loadJSON(keyArtists, &artists)
	records := loadRecords(artists)
	var noMbid []ArtistRef
	_ = loadJSON(keyNoMbid, &noMbid)
	home := homePlace()
	// Every gig JamBase lists is stored, so changing this never costs a lookup.
	monthsAhead := max(int(configInt("monthsAhead", 0)), 0)
	b := loadBudget()
	users, err := targetUsers()
	if err != nil {
		return err
	}
	var failed []string
	for _, u := range users {
		arts, err := libraryArtists(u)
		if err != nil {
			pdk.Log(pdk.LogWarn, logPrefix+"could not read "+u+"'s artists, skipping: "+err.Error())
			failed = append(failed, u)
			continue
		}
		visible := map[string]bool{}
		for _, a := range arts {
			visible[a.ID] = true
		}
		p := buildPayload(artists, records, noMbid, visible, artistPlays(u), nowFn(), monthsAhead)
		p.Home, p.Problem = home, st.Problem
		p.Stats.LookupsUsed, p.Stats.LookupLimit = b.Used, b.Limit
		if st.CompletedAt != 0 {
			p.ScanCompletedAt = time.UnixMilli(st.CompletedAt).UTC().Format(time.RFC3339)
		}
		data, err := json.Marshal(p)
		if err != nil {
			return err
		}
		if _, err := writePlaylist(u, data); err != nil {
			pdk.Log(pdk.LogError, logPrefix+"writing "+u+"'s results: "+err.Error())
			failed = append(failed, u)
			continue
		}
		pdk.Log(pdk.LogInfo, fmt.Sprintf(logPrefix+"%s: %d gigs by %d artists (%d KB)", u, len(p.Gigs), p.Stats.ArtistsWithGigs, len(data)/1024))
	}
	if len(failed) > 0 {
		return fmt.Errorf("could not publish for %s", strings.Join(failed, ", "))
	}
	return nil
}

// homePlace is the home city from the settings, with its position looked up once and remembered.
func homePlace() *Home {
	city, country := configString("homeCity", ""), strings.ToUpper(configString("homeCountry", ""))
	if city == "" && country == "" {
		return nil
	}
	var h Home
	if loadJSON(keyHome, &h) == nil && h.City == city && h.Country == country {
		return &h
	}
	h = Home{City: city, Country: country}
	if city != "" && apiKey() != "" {
		lat, lon, found, err := findCity(city, country)
		if err != nil {
			pdk.Log(pdk.LogWarn, logPrefix+"looking up "+city+": "+err.Error())
			return &h // not saved, so the next check tries again
		}
		if found {
			h.Lat, h.Lon = lat, lon
		} else {
			h.NotFound = true
			pdk.Log(pdk.LogWarn, logPrefix+"JamBase doesn't know the city "+city+"; check the spelling and country")
		}
	}
	_ = saveJSON(keyHome, h)
	return &h
}

func loadRecords(artists []scanArtist) map[string]artistRecord {
	out := make(map[string]artistRecord, len(artists))
	for i := 0; i < len(artists); i += 100 {
		var keys []string
		for _, a := range artists[i:min(i+100, len(artists))] {
			keys = append(keys, keyArtistPref+a.ID)
		}
		vals, err := host.KVStoreGetMany(keys)
		if err != nil {
			pdk.Log(pdk.LogWarn, logPrefix+"reading results: "+err.Error())
			continue
		}
		for _, raw := range vals {
			var r artistRecord
			if json.Unmarshal(raw, &r) == nil && r.ArtistID != "" {
				out[r.ArtistID] = r
			}
		}
	}
	return out
}

// targetUsers is the configured user list, or every user when it is blank.
func targetUsers() ([]string, error) {
	var out []string
	if raw := configString("users", ""); raw != "" {
		for _, u := range strings.Split(raw, ",") {
			if u = strings.TrimSpace(u); u != "" {
				out = append(out, u)
			}
		}
		return out, nil
	}
	all, err := host.UsersGetUsers()
	if err != nil {
		return nil, fmt.Errorf("listing users: %w", err)
	}
	for _, u := range all {
		out = append(out, u.UserName)
	}
	return out, nil
}

// scanUser is the account the library is read as: the first admin.
func scanUser() string {
	if admins, err := host.UsersGetAdmins(); err == nil && len(admins) > 0 {
		return admins[0].UserName
	}
	if users, err := targetUsers(); err == nil && len(users) > 0 {
		return users[0]
	}
	return ""
}

func loadState() scanState {
	var st scanState
	_ = loadJSON(keyScan, &st)
	return st
}

func saveState(st scanState) {
	if err := saveJSON(keyScan, st); err != nil {
		pdk.Log(pdk.LogError, logPrefix+"saving progress: "+err.Error())
	}
}

func loadJSON(key string, out any) error {
	raw, ok, err := host.KVStoreGet(key)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("%s not stored", key)
	}
	return json.Unmarshal(raw, out)
}

func saveJSON(key string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return host.KVStoreSet(key, data)
}

func apiKey() string { return configString("apiKey", "") }

func configString(key, def string) string {
	if v, ok := host.ConfigGet(key); ok && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	return def
}

func configInt(key string, def int64) int64 {
	if v, ok := host.ConfigGetInt(key); ok {
		return v
	}
	return def
}

func main() {}
