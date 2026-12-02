package guard

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestBrowserApproval(t *testing.T) {
	for choice, want := range map[string]Answer{"allow": Approved, "deny": Denied} {
		t.Run(choice, func(t *testing.T) {
			got, err := confirmBrowser(context.Background(), Prompt{Body: "<private>"}, func(ctx context.Context, link string) error {
				u, err := url.Parse(link)
				if err != nil {
					return err
				}
				resp, err := http.Get(link)
				if err != nil {
					return err
				}
				b, err := io.ReadAll(resp.Body)
				resp.Body.Close()
				if err != nil || !strings.Contains(string(b), "&lt;private&gt;") {
					return errors.New("missing escaped prompt")
				}
				for _, origin := range []string{"https://example.org", "http://" + u.Host} {
					r, err := http.NewRequestWithContext(ctx, "POST", link, strings.NewReader("choice="+choice))
					if err != nil {
						return err
					}
					r.Header.Set("Origin", origin)
					r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
					res, err := http.DefaultClient.Do(r)
					if err != nil {
						return err
					}
					res.Body.Close()
					if origin == "https://example.org" && res.StatusCode != 403 {
						return errors.New("foreign origin accepted")
					}
				}
				return nil
			})
			if err != nil || got != want {
				t.Fatalf("answer %v, error %v", got, err)
			}
		})
	}
}
func TestUnavailableBrowserRefusesAction(t *testing.T) {
	a, err := confirmBrowser(context.Background(), Prompt{}, func(context.Context, string) error { return errors.New("no desktop") })
	if a != NoChannel || err == nil {
		t.Fatalf("answer %v, error %v", a, err)
	}
}
