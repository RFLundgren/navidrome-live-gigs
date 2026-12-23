# Live Gigs for Navidrome

**See when the artists in your library are playing near you, in your country, or anywhere in the world.**

Live Gigs is a Navidrome plugin. Once a day it asks [JamBase](https://www.jambase.com) for the upcoming gigs of the artists in your library, and builds a list for every user. The lists show up in:

- **Navidrome's web interface** ([navidrome_experimental](https://github.com/RFLundgren/navidrome_experimental)): a **Live Gigs** page in the sidebar and **Upcoming gigs** on artist pages (`:develop` image, December 2026 or later).
- **[Cirque](https://github.com/RFLundgren/Cirque_Release)** for Android phones and tablets (0.1.220 or later) and **[Cirque Desktop](https://github.com/RFLundgren/Cirque_Desktop_Release)** for Windows (1.0.44 or later): gigs near you on Home, a **Live Gigs** page and upcoming gigs on artist pages. Each user can also choose how many months ahead to show.

Each of them can show gigs near your home city, in one country, across Europe, or everywhere, and links to the ticket page.

A playlist can only hold songs you own, so the list isn't a playlist. The plugin keeps a `Gigs-Data` playlist for each user and stores the results as JSON in its comment. Other Subsonic apps just see an empty playlist.

Concert data by <a href="https://www.jambase.com" rel="nofollow">JamBase</a>.

## Requirements

- Navidrome with plugins enabled, recent enough to have plugin task queues and actions. The `navidrome_experimental` `:develop` image has both.
- Artists tagged with MusicBrainz artist IDs (`MUSICBRAINZ_ARTISTID` / `MUSICBRAINZ_ALBUMARTISTID`), which MusicBrainz Picard and beets write for you. Artists without an ID are skipped, and the results list them.
- Your own JamBase API key. Each server needs its own; everyone on the server shares it.

## Installation

### 1. Get a JamBase key

1. Go to the [JamBase sign-up page](https://data.jambase.com/signup) and create an account. The trial lasts 14 days and includes 1,000 lookups.
2. Open **Account**, then **API keys**, and copy the key. It starts with `jbd_`.
3. To carry on after the trial, move to JamBase's free **Developer** plan, which is for non-commercial use. At the time of writing it includes 1,000 lookups a month, shows gigs up to 6 months ahead, and charges for lookups beyond that. This plugin stops before the limit (see [Lookups](#lookups)). Check JamBase's current terms when you sign up.

### 2. Copy the plugin to the server

Download `live-gigs.ndp` from the [latest release](https://github.com/RFLundgren/navidrome-live-gigs/releases/latest) and put it in your Navidrome plugins folder (for a Docker install, the `plugins` folder inside your data volume). Keep the file name: Navidrome uses it as the plugin's ID.

With plugin auto-reload on, Navidrome picks the file up within a few seconds. Otherwise restart Navidrome. When you copy a newer version over an old one later, click **Enable** on its page again. Your settings and stored results are kept. Don't delete the old file first: that deletes both, including your key.

### 3. Set it up

1. Sign in to Navidrome in your browser as an admin.
2. Click the **person icon** at the top right, then **Plugins**, then **Live Gigs**.
3. Under **Configuration**, paste your key into **JamBase API Key**, and fill in **Home City** and **Home Country Code**. Click **Save**.
4. In the **Users Permission** section, turn on **Allow all users**, or pick the users who should get results, including your admin account, since the library is read as the admin.
5. Click **Enable** at the top of the page.

| Setting | Default | What it does |
|---|---|---|
| JamBase API Key | blank | Your key. Clearing it deletes the stored gigs. |
| Home City | blank | The centre of "near me", for example `Melbourne`. |
| Home Country Code | blank | Two letters, for example `AU`, `US`, `GB` or `DE`. |
| Months Ahead | blank (all) | Only show gigs in the next this many months, from 1 to 24. Blank shows every gig JamBase lists; its free plan lists about 6 months ahead. |
| Monthly Lookup Limit | 900 | The plugin stops at this many lookups a month. 1000 is the most you can set. |
| Minimum Albums Owned | 1 | Only check artists you have at least this many albums by. |
| Users | blank (everyone) | Comma-separated usernames who get results. |
| Daily Check Schedule | `15 5 * * *` | When the check runs, as a cron expression in the server's time zone. |

### 4. Run the first check

The first check starts on its own shortly after the plugin is enabled. To start one yourself, click **Check Now** in the **Actions** section. **Rebuild Results** rebuilds the lists from the last check without asking JamBase for gigs again.

To watch progress on a Docker install, run:

```
docker logs -f navidrome 2>&1 | grep "Live Gigs"
```

### Changing settings later

Click **Save** after a change. The plugin restarts, and within about a minute the lists are rebuilt with the new settings. Changing **Months Ahead** uses no lookups of its own, because the plugin keeps every gig JamBase lists and only picks which ones to show. A daily check that is due still runs as usual.

## Lookups

JamBase counts every request, so the plugin does too, and it never goes past the monthly limit.

- **Finding an artist** the first time takes one lookup. Your most-played artists go first. A library with more artists than the limit is filled in over the following months.
- **Refreshing** known artists is much cheaper, because up to 40 artists share one lookup. About a third of the limit is kept back for this.
- If the refreshes would use too much, they are spread over several days.

When the limit is reached, the gigs already found stay on show, with a note that some may be out of date.

## Privacy

Only MusicBrainz and JamBase artist IDs, your home city and country, and your API key are sent, and only to `api.data.jambase.com`. No user names, play counts, file names or audio leave your server. The key is stored in Navidrome's plugin settings and never appears in the results or the log. Ticket links open the seller's own site.

## Results format (for client apps)

Each user's results are in the `comment` of their own playlist named **`Gigs-Data`**. Find it with `getPlaylists`, take the one the user owns, and read `comment` from `getPlaylist?id=...`. No playlist means the plugin isn't installed or hasn't finished a check, so clients should hide the feature.

```json
{
  "version": 1,
  "generatedAt": "2026-12-22T02:47:21Z",
  "scanCompletedAt": "2026-12-22T02:47:20Z",
  "home": { "city": "Melbourne", "country": "AU", "lat": -37.82, "lon": 144.975 },
  "gigs": [
    {
      "id": "jambase:123", "date": "2027-05-20", "time": "19:30",
      "venue": "Example Hall", "city": "Adelaide", "country": "AU", "countryName": "Australia",
      "lat": -34.92, "lon": 138.6,
      "ticketUrl": "https://…", "eventUrl": "https://www.jambase.com/show/…",
      "artists": [ { "artistId": "3f2a…", "artistName": "Gloryhammer", "plays": 312 } ]
    }
  ],
  "artistsWithoutMbid": [ { "artistId": "…", "artistName": "…" } ],
  "artistsNotFound": [ { "artistId": "…", "artistName": "…" } ],
  "stats": { "artistsChecked": 412, "artistsWaiting": 0, "artistsWithGigs": 96, "lookupsUsed": 430, "lookupLimit": 900 }
}
```

| Field | Meaning |
|---|---|
| `version` | Format version. New fields can appear without a bump; a bump means a breaking change. |
| `problem` | Only there when something is wrong: `key` (JamBase refused the key), `limit` (the month's lookups are used up) or `unreachable`. |
| `home` | The configured home. `notFound` is true when JamBase doesn't know the city; without `lat` and `lon`, don't offer "near me". |
| `gigs` | Upcoming gigs, soonest first, at most 2000. |
| `date`, `endDate`, `time` | The venue's own local date and time. Don't convert them. `endDate` is only there for gigs over several days. |
| `festival` | The festival's name, when it is one. |
| `region`, `country`, `countryName` | State or region, ISO two-letter code, and the country's name. |
| `status` | `postponed` or `rescheduled`; missing for a normal gig. Cancelled gigs are left out. |
| `ticketUrl`, `eventUrl` | The ticket page and the JamBase event page. Link to `ticketUrl` exactly as given, or to `eventUrl` when there is none. |
| `artists` | The library artists playing, with their Navidrome artist ID and the user's play count. |
| `artistsWithoutMbid` | Artists skipped because they have no MusicBrainz ID in the tags. |
| `artistsNotFound` | Artists JamBase doesn't know. |

Clients that show this data must show "Concert data by JamBase" with a link to https://www.jambase.com on the same screen.

## Troubleshooting

- **The key wasn't accepted.** Copy it again from **Account**, then **API keys**, and check the trial hasn't run out.
- **An artist you know is touring isn't listed.** They need a MusicBrainz artist ID in the tags, and JamBase has to list the gig. `artistsNotFound` shows the artists JamBase doesn't know.
- **"Near me" isn't offered.** Fill in both Home City and Home Country Code, and use the city's usual English spelling.

## Release notes

### 0.2.0

First public release.

- Upcoming gigs by your library's artists from JamBase, checked once a day, for every user.
- A monthly lookup limit, so the plugin stops before JamBase's free allowance runs out.
- **Months Ahead** limits how far ahead the lists go.

## Building from source

Needs Go and [TinyGo](https://tinygo.org) 0.41.1. The `go.mod` replace expects a `navidrome-experimental` checkout next to this folder.

```powershell
tinygo build -opt=2 -scheduler=none -no-debug -target wasip1 -buildmode=c-shared -o plugin.wasm .
Compress-Archive -Path manifest.json, plugin.wasm -DestinationPath live-gigs.zip -Force; Move-Item live-gigs.zip live-gigs.ndp -Force
```

Run the tests with `go test ./...`. `go test -run Live ./...` with a key in `JBD_API_KEY` also checks the lookups against the real JamBase.

## License

GPL-3.0, like Navidrome.
