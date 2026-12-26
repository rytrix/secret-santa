package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func fakeResponse(r *http.Request, status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Status:     fmt.Sprintf("%d %s", status, http.StatusText(status)),
		Header:     http.Header{},
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    r,
	}
}

// Fake uploads, by the path of their URL.
var uploads = map[string]string{
	"/one":   "\xFF\xD8\xFF\xE0 one",
	"/two":   "\x89PNG\r\n\x1a\n two",
	"/three": "GIF89a three",
	"/text":  "not an image",
}

// giftHarness runs /santa gift through onInteraction with all HTTP faked, so
// nothing reaches the network.
type giftHarness struct {
	bot   *Bot
	s     *discordgo.Session
	dir   string // this round's attachment folder
	reply string // last reply text shown to the caller
}

func newGiftHarness(t *testing.T) *giftHarness {
	t.Helper()
	tmp := t.TempDir()
	store, err := OpenStore(filepath.Join(tmp, "santa.json"))
	if err != nil {
		t.Fatal(err)
	}
	e := &Event{
		GuildID: "g", CreatedAt: time.Unix(1, 0), Drawn: true,
		People: map[string]*Participant{
			"santa": {ID: "santa", Name: "Santa"},
			"rec":   {ID: "rec", Name: "Rec"},
		},
		Assignments: map[string]string{"santa": "rec", "rec": "santa"},
	}
	store.Events["g"] = e
	h := &giftHarness{bot: &Bot{store: store, attachmentsDir: filepath.Join(tmp, "att")}}
	h.dir = filepath.Join(h.bot.attachmentsDir, e.Key())

	h.s, err = discordgo.New("Bot test")
	if err != nil {
		t.Fatal(err)
	}
	h.s.Client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		var body struct {
			Content string `json:"content"`
		}
		if r.Body != nil {
			json.NewDecoder(r.Body).Decode(&body)
		}
		if body.Content != "" {
			h.reply = body.Content
		}
		return fakeResponse(r, http.StatusOK, "{}"), nil
	})}

	oldClient := httpClient
	t.Cleanup(func() { httpClient = oldClient })
	httpClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if b, ok := uploads[r.URL.Path]; ok {
			return fakeResponse(r, http.StatusOK, b), nil
		}
		return fakeResponse(r, http.StatusNotFound, ""), nil
	})}
	return h
}

// gift submits /santa gift as Discord would send it. Each option is
// "<option name>=<upload name>".
func (h *giftHarness) gift(t *testing.T, options ...string) {
	t.Helper()
	opts := []any{}
	resolved := map[string]any{}
	for _, o := range options {
		name, upload, _ := strings.Cut(o, "=")
		id := "id-" + upload
		opts = append(opts, map[string]any{"name": name, "type": 11, "value": id})
		resolved[id] = map[string]any{"id": id, "filename": upload, "size": 20, "url": "https://cdn.test/" + upload}
	}
	raw, err := json.Marshal(map[string]any{
		"id": "i", "application_id": "app", "token": "tok", "type": 2, "guild_id": "g",
		"member": map[string]any{"user": map[string]any{"id": "santa", "username": "santa"}, "permissions": "0"},
		"data": map[string]any{
			"id": "c", "name": "santa", "type": 1,
			"options":  []any{map[string]any{"name": "gift", "type": 1, "options": opts}},
			"resolved": map[string]any{"attachments": resolved},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	var i discordgo.InteractionCreate
	if err := json.Unmarshal(raw, &i); err != nil {
		t.Fatal(err)
	}
	h.reply = ""
	h.bot.onInteraction(h.s, &i)
}

// checkSaved checks that the saved gift is exactly these uploads, in order,
// both in santa.json and on disk, with no stray files.
func (h *giftHarness) checkSaved(t *testing.T, want ...string) {
	t.Helper()
	saved, err := OpenStore(h.bot.store.path) // reread, to check what was written
	if err != nil {
		t.Fatal(err)
	}
	names := saved.Events["g"].People["santa"].Attachments
	if len(names) != len(want) {
		t.Fatalf("saved %d images %q, want %d", len(names), names, len(want))
	}
	for k, name := range names {
		b, err := os.ReadFile(filepath.Join(h.dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if string(b) != uploads["/"+want[k]] {
			t.Errorf("image %d = %q, want upload %q", k+1, b, want[k])
		}
	}
	entries, err := os.ReadDir(h.dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != len(want) {
		t.Errorf("%d files on disk, want %d", len(entries), len(want))
	}
}

func (h *giftHarness) checkReply(t *testing.T, want string) {
	t.Helper()
	if !strings.Contains(h.reply, want) {
		t.Errorf("reply = %q, want it to contain %q", h.reply, want)
	}
}

func TestGiftSavesEveryImage(t *testing.T) {
	cases := []struct {
		name    string
		options []string
		want    []string
		reply   string
	}{
		{"one", []string{"image1=one"}, []string{"one"}, "(1 image)"},
		{"three", []string{"image1=one", "image2=two", "image3=three"}, []string{"one", "two", "three"}, "(3 images)"},
		{"filled out of order", []string{"image3=three", "image1=one", "image2=two"}, []string{"one", "two", "three"}, "(3 images)"},
		{"first slot empty", []string{"image2=two", "image3=three"}, []string{"two", "three"}, "(2 images)"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := newGiftHarness(t)
			h.gift(t, c.options...)
			h.checkReply(t, c.reply)
			h.checkSaved(t, c.want...)
		})
	}
}

func TestGiftReplacesEarlierImages(t *testing.T) {
	h := newGiftHarness(t)
	h.gift(t, "image1=one", "image2=two", "image3=three")
	h.gift(t, "image1=three", "image2=one")
	h.checkReply(t, "(2 images)")
	h.checkSaved(t, "three", "one")
}

// If any image is bad the whole gift is refused: the earlier gift stays, and
// the images already downloaded are cleaned up.
func TestGiftBadImageKeepsEarlierGift(t *testing.T) {
	for upload, reply := range map[string]string{
		"text":    "isn't a JPEG, PNG, GIF or WebP",
		"missing": "Something went wrong", // download fails with a 404
	} {
		t.Run(upload, func(t *testing.T) {
			h := newGiftHarness(t)
			h.gift(t, "image1=one", "image2=two")
			h.gift(t, "image1=three", "image2="+upload)
			h.checkReply(t, reply)
			h.checkSaved(t, "one", "two")
		})
	}
}
