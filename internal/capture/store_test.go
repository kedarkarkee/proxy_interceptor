package capture

import (
	"net/http"
	"testing"
)

func TestStoreSinceAndEpoch(t *testing.T) {
	s := NewStore(Limits{})
	a := s.Add(&Entry{Method: "GET"})
	b := s.Add(&Entry{Method: "POST"})
	c := s.Since(0, 0)
	if len(c.Entries) != 2 || c.Epoch != 1 {
		t.Fatalf("first poll: %+v", c)
	}
	// Nothing changed -> nothing returned.
	if c2 := s.Since(c.Epoch, c.Seq); len(c2.Entries) != 0 {
		t.Fatalf("expected no changes, got %d", len(c2.Entries))
	}
	s.Update(a, func(e *Entry) { e.Status = 200; e.State = StateComplete })
	c3 := s.Since(c.Epoch, c.Seq)
	if len(c3.Entries) != 1 || c3.Entries[0].ID != a || c3.Entries[0].Status != 200 {
		t.Fatalf("expected update of a: %+v", c3.Entries)
	}
	s.Clear()
	c4 := s.Since(c3.Epoch, c3.Seq)
	if c4.Epoch == c3.Epoch || c4.Count != 0 {
		t.Fatalf("clear should bump epoch: %+v", c4)
	}
	if _, ok := s.Get(b); ok {
		t.Fatal("entry survived clear")
	}
}

func TestStoreEvictionByCount(t *testing.T) {
	s := NewStore(Limits{MaxEntries: 3})
	for range 5 {
		s.Add(&Entry{})
	}
	c := s.Since(0, 0)
	if c.Count != 3 || c.MinID != 3 || c.Entries[0].ID != 3 {
		t.Fatalf("eviction wrong: count=%d min=%d", c.Count, c.MinID)
	}
}

func TestStoreEvictionByBytes(t *testing.T) {
	s := NewStore(Limits{MaxBytes: 10_000})
	for range 5 {
		id := s.Add(&Entry{})
		s.Update(id, func(e *Entry) { e.RespBody = Body{Data: make([]byte, 4000), Size: 4000} })
	}
	if n := s.Len(); n != 2 {
		t.Fatalf("expected 2 entries to fit, have %d", n)
	}
}

func TestPause(t *testing.T) {
	s := NewStore(Limits{})
	s.SetPaused(true)
	if id := s.Add(&Entry{}); id != 0 || s.Len() != 0 {
		t.Fatal("paused store recorded an entry")
	}
	s.Update(0, func(e *Entry) { t.Fatal("update on id 0 must be a no-op") })
	s.SetPaused(false)
	if s.Add(&Entry{}) == 0 {
		t.Fatal("unpaused store did not record")
	}
}

func TestGetReturnsCopy(t *testing.T) {
	s := NewStore(Limits{})
	id := s.Add(&Entry{ReqHeaders: http.Header{"A": {"1"}}})
	e, _ := s.Get(id)
	e.ReqHeaders.Set("A", "changed")
	e2, _ := s.Get(id)
	if e2.ReqHeaders.Get("A") != "1" {
		t.Fatal("Get leaked internal header map")
	}
}

func TestLimitBuffer(t *testing.T) {
	b := &LimitBuffer{Limit: 5}
	b.Write([]byte("abc"))
	b.Write([]byte("defgh"))
	body := b.Body()
	if string(body.Data) != "abcde" || body.Size != 8 || !body.Truncated {
		t.Fatalf("%q %d %v", body.Data, body.Size, body.Truncated)
	}
}

func TestResourceType(t *testing.T) {
	cases := []struct{ mime, path, want string }{
		{"application/json", "/api", "xhr"},
		{"text/html", "/", "document"},
		{"image/png", "/a.png", "image"},
		{"application/javascript", "/a", "script"},
		{"", "/static/app.js?v=1", "script"},
		{"", "/logo.svg", "image"},
		{"", "/api/users", "other"},
		{"font/woff2", "/f", "font"},
	}
	for _, c := range cases {
		if got := ResourceType(KindHTTP, c.mime, c.path); got != c.want {
			t.Errorf("ResourceType(%q,%q)=%s want %s", c.mime, c.path, got, c.want)
		}
	}
}
