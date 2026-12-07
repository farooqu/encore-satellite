package cast

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// The Lounge and player request shapes follow Vibecast (MIT), revision
// 475562194a9e06fcb1192238c2d6591c6b309e55.
const (
	playerAgent = "com.google.android.youtube/20.10.38"
	loungeAgent = "Mozilla/5.0 (Linux; Android 11) AppleWebKit/537.36 Chrome/120 Safari/537.36 CrKey/1.56"
	nextAgent   = "Mozilla/5.0 (Windows NT 10.0; WOW64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/75.0.3770.142 Safari/537.36; SMART-TV; Tizen 4.0,gzip(gfe)"
)

var youtubeHTTPClient = &http.Client{
	Timeout: 70 * time.Second, // longer than a BrowserChannel back-channel poll
	// Tokens are scoped to these endpoints; never forward them on redirects.
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

type youtubeService struct {
	http                      *http.Client
	base, api, deviceID, name string
}

func (y youtubeService) request(ctx context.Context, method, address, agent, kind, body string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, address, strings.NewReader(body))
	if err != nil {
		return nil, errors.New("invalid YouTube request")
	}
	req.Header.Set("User-Agent", agent)
	if kind != "" {
		req.Header.Set("Content-Type", kind)
	}
	res, err := y.http.Do(req)
	if err != nil {
		return nil, errors.New("YouTube connection failed") // Do errors can include private query strings.
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		return nil, fmt.Errorf("YouTube HTTP %d", res.StatusCode)
	}
	return res, nil
}

func (y youtubeService) json(ctx context.Context, method, address, agent, kind, body string, dst any) error {
	res, err := y.request(ctx, method, address, agent, kind, body)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(dst) != nil {
		return errors.New("invalid YouTube response")
	}
	return nil
}

type youtubeStream struct {
	url, title, artist string
	duration           float64
}

func (y youtubeService) resolve(ctx context.Context, item youtubeItem) (youtubeStream, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	body := map[string]any{"videoId": item.videoID, "context": playerContext(item, map[string]any{
		"clientName": "ANDROID", "clientVersion": "20.10.38", "androidSdkVersion": 32, "hl": "en", "gl": "US",
	})}
	if item.credential != "" {
		body["isMdxPlayback"] = true
	}
	encoded, _ := json.Marshal(body)
	var result struct {
		PlayabilityStatus struct{ Status string }
		VideoDetails      struct{ Title, Author, LengthSeconds string }
		StreamingData     struct {
			AdaptiveFormats []struct {
				URL, MimeType string
				ITag, Bitrate int
				AudioTrack    *struct{ AudioIsDefault bool }
			}
		}
	}
	if err := y.json(ctx, http.MethodPost, y.api+"player", playerAgent, "application/json", string(encoded), &result); err != nil {
		return youtubeStream{}, err
	}
	if result.PlayabilityStatus.Status != "OK" {
		return youtubeStream{}, errors.New("YouTube did not authorize playback")
	}
	var best string
	var rank, bitrate int
	for _, f := range result.StreamingData.AdaptiveFormats {
		if !strings.HasPrefix(f.MimeType, "audio/mp4;") || !validAudioURL(f.URL) ||
			(f.AudioTrack != nil && !f.AudioTrack.AudioIsDefault) {
			continue
		}
		// Prefer AAC-LC MP4 (itag 140), which all supported Androids decode.
		preference := 1
		if f.ITag == 140 {
			preference = 2
		}
		if preference > rank || preference == rank && f.Bitrate > bitrate {
			best, rank, bitrate = f.URL, preference, f.Bitrate
		}
	}
	if best == "" {
		return youtubeStream{}, errors.New("YouTube did not return direct AAC audio")
	}
	duration, _ := strconv.ParseInt(result.VideoDetails.LengthSeconds, 10, 32)
	return youtubeStream{best, result.VideoDetails.Title, result.VideoDetails.Author, float64(max(0, duration))}, nil
}

func validAudioURL(value string) bool {
	u, err := url.Parse(value)
	return err == nil && u.Scheme == "https" && u.User == nil && u.Port() == "" &&
		strings.HasSuffix(u.Hostname(), ".googlevideo.com") && u.Path == "/videoplayback"
}

func playerContext(item youtubeItem, client map[string]any) map[string]any {
	context := map[string]any{"client": client}
	if item.credential != "" {
		context["user"] = map[string]any{"credentialTransferTokens": []map[string]string{{"scope": "VIDEO", "token": item.credential}}}
	}
	return context
}

func (y youtubeService) neighbor(ctx context.Context, item youtubeItem, list, params string, index, direction int, remote []string) (youtubeItem, int) {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	devices := make([]map[string]string, 0, len(remote))
	for _, id := range remote {
		devices = append(devices, map[string]string{"deviceId": id})
	}
	body := map[string]any{"videoId": item.videoID, "playlistIndex": index, "enableMdxAutoplay": true, "isMdxPlayback": true,
		"mdxContext": map[string]any{"mdxReceiverContext": map[string]any{"mdxConnectedDevices": devices}},
		"context":    playerContext(item, map[string]any{"clientName": "TVHTML5", "clientVersion": "7.20230405.08.01", "hl": "en", "gl": "US"})}
	if list != "" {
		body["playlistId"] = list
	}
	if params != "" {
		body["params"] = params
	}
	encoded, _ := json.Marshal(body)
	type endpoint struct {
		WatchEndpoint struct {
			VideoID                                        string
			Index                                          json.RawMessage
			WatchEndpointSupportedAuthorizationTokenConfig struct {
				VideoAuthorizationToken struct {
					CredentialTransferTokens []struct{ Scope, Token string }
				}
			}
		}
	}
	var result struct {
		Contents struct {
			SingleColumnWatchNextResults struct {
				Autoplay struct {
					Autoplay struct {
						Sets []struct {
							PreviousVideoRenderer, NextVideoRenderer struct{ AutoplayEndpointRenderer struct{ Endpoint endpoint } }
							AutoplayVideoRenderer                    struct {
								MdxAutoplayVideoRenderer struct{ NavigationEndpoint endpoint }
							}
						}
					}
				}
			}
		}
	}
	if y.json(ctx, http.MethodPost, y.api+"next", nextAgent, "application/json", string(encoded), &result) != nil {
		return youtubeItem{}, 0
	}
	sets := result.Contents.SingleColumnWatchNextResults.Autoplay.Autoplay.Sets
	if len(sets) == 0 {
		return youtubeItem{}, 0
	}
	set := sets[0]
	watch := set.PreviousVideoRenderer.AutoplayEndpointRenderer.Endpoint.WatchEndpoint
	if direction > 0 {
		watch = set.NextVideoRenderer.AutoplayEndpointRenderer.Endpoint.WatchEndpoint
		if watch.VideoID == "" {
			watch = set.AutoplayVideoRenderer.MdxAutoplayVideoRenderer.NavigationEndpoint.WatchEndpoint
		}
	}
	if !validVideoID(watch.VideoID) || watch.VideoID == item.videoID {
		return youtubeItem{}, 0
	}
	next := youtubeItem{videoID: watch.VideoID}
	for _, token := range watch.WatchEndpointSupportedAuthorizationTokenConfig.VideoAuthorizationToken.CredentialTransferTokens {
		if token.Scope == "VIDEO" || token.Scope == "" {
			next.credential = token.Token
			break
		}
	}
	if len(watch.Index) != 0 {
		index = int(loungeNumber(watch.Index))
	} else {
		index = max(0, index+direction)
	}
	return next, index
}
