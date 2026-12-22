package main

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"github.com/navidrome/navidrome/plugins/pdk/go/host"
)

const dataPlaylistName = "Gigs-Data"

// subsonic calls the Subsonic API as user and treats a "failed" status as an error.
func subsonic(endpoint, user string, out any) error {
	uri := endpoint
	if strings.Contains(uri, "?") {
		uri += "&u=" + url.QueryEscape(user)
	} else {
		uri += "?u=" + url.QueryEscape(user)
	}
	body, err := host.SubsonicAPICall(uri)
	if err != nil {
		return err
	}
	var status struct {
		SR struct {
			Status string `json:"status"`
			Error  struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		} `json:"subsonic-response"`
	}
	if json.Unmarshal([]byte(body), &status) == nil && status.SR.Status == "failed" {
		return fmt.Errorf("%s: subsonic error %d: %s", strings.SplitN(endpoint, "?", 2)[0], status.SR.Error.Code, status.SR.Error.Message)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal([]byte(body), out)
}

type libArtist struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	AlbumCount int    `json:"albumCount"`
	MBID       string `json:"musicBrainzId"`
}

// libraryArtists lists the album artists user can see.
func libraryArtists(user string) ([]libArtist, error) {
	var r struct {
		SR struct {
			Artists struct {
				Index []struct {
					Artist []libArtist `json:"artist"`
				} `json:"index"`
			} `json:"artists"`
		} `json:"subsonic-response"`
	}
	if err := subsonic("getArtists", user, &r); err != nil {
		return nil, err
	}
	var out []libArtist
	for _, ix := range r.SR.Artists.Index {
		out = append(out, ix.Artist...)
	}
	return out, nil
}

// artistPlays sums the user's album play counts per artist, from their most played albums.
func artistPlays(user string) map[string]int {
	plays := map[string]int{}
	const size = 500
	for offset := 0; offset < 5000; offset += size {
		var r struct {
			SR struct {
				AlbumList2 struct {
					Album []struct {
						ArtistID  string `json:"artistId"`
						PlayCount int    `json:"playCount"`
					} `json:"album"`
				} `json:"albumList2"`
			} `json:"subsonic-response"`
		}
		if err := subsonic(fmt.Sprintf("getAlbumList2?type=frequent&size=%d&offset=%d", size, offset), user, &r); err != nil {
			break
		}
		for _, a := range r.SR.AlbumList2.Album {
			plays[a.ArtistID] += a.PlayCount
		}
		if len(r.SR.AlbumList2.Album) < size {
			break
		}
	}
	return plays
}

func playlistKey(user string) string { return "lg:playlist:" + strings.ToLower(user) }

// findOrCreatePlaylist returns the id of the user's own Gigs-Data playlist, creating it if needed.
func findOrCreatePlaylist(user string) (string, error) {
	if raw, ok, err := host.KVStoreGet(playlistKey(user)); err == nil && ok && len(raw) > 0 {
		return string(raw), nil
	}
	var lists struct {
		SR struct {
			Playlists struct {
				Playlist []struct {
					ID    string `json:"id"`
					Name  string `json:"name"`
					Owner string `json:"owner"`
				} `json:"playlist"`
			} `json:"playlists"`
		} `json:"subsonic-response"`
	}
	if err := subsonic("getPlaylists", user, &lists); err != nil {
		return "", err
	}
	for _, pl := range lists.SR.Playlists.Playlist {
		// Another user's public Gigs-Data playlist is visible too; only take the user's own.
		if pl.Name == dataPlaylistName && (pl.Owner == "" || strings.EqualFold(pl.Owner, user)) {
			_ = host.KVStoreSet(playlistKey(user), []byte(pl.ID))
			return pl.ID, nil
		}
	}
	var created struct {
		SR struct {
			Playlist struct {
				ID string `json:"id"`
			} `json:"playlist"`
		} `json:"subsonic-response"`
	}
	if err := subsonic("createPlaylist?name="+url.QueryEscape(dataPlaylistName), user, &created); err != nil {
		return "", err
	}
	if created.SR.Playlist.ID == "" {
		return "", fmt.Errorf("createPlaylist returned no id")
	}
	_ = host.KVStoreSet(playlistKey(user), []byte(created.SR.Playlist.ID))
	return created.SR.Playlist.ID, nil
}

// writePlaylist stores the payload JSON in the comment of the user's Gigs-Data playlist.
// A cached id that has gone stale (the playlist was deleted) is dropped and the playlist recreated once.
func writePlaylist(user string, data []byte) (string, error) {
	update := func(id string) error {
		return subsonic("updatePlaylist?playlistId="+url.QueryEscape(id)+"&comment="+url.QueryEscape(string(data)), user, nil)
	}
	id, err := findOrCreatePlaylist(user)
	if err != nil {
		return "", err
	}
	if err := update(id); err != nil {
		_ = host.KVStoreDelete(playlistKey(user))
		if id, err = findOrCreatePlaylist(user); err != nil {
			return "", err
		}
		if err := update(id); err != nil {
			return "", err
		}
	}
	return id, nil
}
