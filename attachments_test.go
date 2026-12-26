package main

import (
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/bwmarrin/discordgo"
)

func TestPictureExt(t *testing.T) {
	cases := []struct{ in, want string }{
		{"\xFF\xD8\xFF\xE0", ".jpg"},
		{"\x89PNG\r\n\x1a\n", ".png"},
		{"GIF89a", ".gif"},
		{"RIFF\x00\x00\x00\x00WEBPVP8 ", ".webp"},
		{"", ""},
		{"hello", ""},
		{"%PDF-1.7", ""},
		{"\x00\x00\x00\x18ftypheic", ""},
	}
	for _, c := range cases {
		if got := pictureExt([]byte(c.in)); got != c.want {
			t.Errorf("pictureExt(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// Every image must go out, in order, even when they don't fit in one message.
func TestGiftMessages(t *testing.T) {
	dir := t.TempDir()
	names := []string{"a.jpg", "b.png", "c.gif"}
	for _, n := range names {
		b := make([]byte, 3<<20) // two fit in a message, three don't
		copy(b, n)
		if err := os.WriteFile(filepath.Join(dir, n), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var contents, sent []string
	err := giftMessages("hi", dir, names, func(content string, files []*discordgo.File) error {
		contents = append(contents, content)
		for _, f := range files {
			b, err := io.ReadAll(f.Reader)
			if err != nil {
				return err
			}
			sent = append(sent, f.Name+"="+string(b[:5]))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(contents) != 2 || contents[0] != "hi" || contents[1] != "" {
		t.Errorf("contents = %q, want text on the first of two messages", contents)
	}
	want := []string{"gift-1.jpg=a.jpg", "gift-2.png=b.png", "gift-3.gif=c.gif"}
	if len(sent) != len(want) {
		t.Fatalf("sent = %q, want %q", sent, want)
	}
	for i := range want {
		if sent[i] != want[i] {
			t.Errorf("sent[%d] = %q, want %q", i, sent[i], want[i])
		}
	}

	// Text-only gifts still produce one message.
	calls := 0
	giftMessages("hi", dir, nil, func(string, []*discordgo.File) error { calls++; return nil })
	if calls != 1 {
		t.Errorf("text-only gift sent %d messages, want 1", calls)
	}
}
