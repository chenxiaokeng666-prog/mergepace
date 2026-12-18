package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/codehost/githubhost/githubtest"
)

func TestApproversCountsAndSkipsBots(t *testing.T) {
	var query string
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query = r.URL.RawQuery
		fmt.Fprint(w, `[{"login":"ann","type":"User"},{"login":"dependabot[bot]","type":"Bot"},{"login":"bob","type":"User"}]`)
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
	got, err := c.Approvers(context.Background(), "o", "r")
	if err != nil || !reflect.DeepEqual(got, []string{"ann", "bob"}) {
		t.Fatalf("got %v, %v; want ann, bob", got, err)
	}
	if !strings.Contains(query, "affiliation=all") || !strings.Contains(query, "permission=push") {
		t.Errorf("query %q lacks affiliation=all and permission=push", query)
	}
}

func TestApproversPagesAndStopsAtCap(t *testing.T) {
	pages := 0
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pages++
		var out []map[string]string
		for i := 0; i < 100; i++ {
			out = append(out, map[string]string{"login": fmt.Sprintf("u%d-%s", i, r.URL.Query().Get("page")), "type": "User"})
		}
		json.NewEncoder(w).Encode(out)
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
	got, err := c.Approvers(context.Background(), "o", "r")
	if err != nil || len(got) != MaxApprovers || pages != 1 {
		t.Fatalf("got %d accounts in %d pages, %v; want %d in 1", len(got), pages, err, MaxApprovers)
	}
}

func TestApproversPagesWhenBotsFillAPage(t *testing.T) {
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var out []map[string]string
		if r.URL.Query().Get("page") == "1" {
			for i := 0; i < 100; i++ {
				out = append(out, map[string]string{"login": fmt.Sprintf("b%d[bot]", i), "type": "Bot"})
			}
		} else {
			out = append(out, map[string]string{"login": "zed", "type": "User"})
		}
		json.NewEncoder(w).Encode(out)
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
	got, err := c.Approvers(context.Background(), "o", "r")
	if err != nil || !reflect.DeepEqual(got, []string{"zed"}) {
		t.Fatalf("got %v, %v; want zed from page 2", got, err)
	}
}

func TestApproversUnknownWhenPagesRunOut(t *testing.T) {
	pages := 0
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pages++
		var out []map[string]string
		for i := 0; i < 100; i++ {
			out = append(out, map[string]string{"login": fmt.Sprintf("b%d-%s[bot]", i, r.URL.Query().Get("page")), "type": "Bot"})
		}
		out[0] = map[string]string{"login": "ann" + r.URL.Query().Get("page"), "type": "User"}
		json.NewEncoder(w).Encode(out)
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
	got, err := c.Approvers(context.Background(), "o", "r")
	if err == nil || got != nil || pages != 3 {
		t.Fatalf("got %v, %v after %d pages; want an error (not known, not 3) after 3", got, err, pages)
	}
	if !errors.Is(err, ErrApproversUnknown) || !strings.Contains(err.Error(), "mostly bots") || !strings.Contains(err.Error(), "in o/r isn't known") {
		t.Errorf("error %q: want ErrApproversUnknown, saying mostly bots in o/r isn't known", err)
	}
}

func TestApproversSkipDoesNotCountTowardsCap(t *testing.T) {
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		out := []map[string]string{{"login": "Reviewer-1", "type": "User"}, {"login": "reviewer-2", "type": "User"}}
		for i := 0; i < MaxApprovers; i++ {
			out = append(out, map[string]string{"login": fmt.Sprintf("u%d", i), "type": "User"})
		}
		json.NewEncoder(w).Encode(out)
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
	got, err := c.Approvers(context.Background(), "o", "r", "reviewer-1", "REVIEWER-2")
	if err != nil || len(got) != MaxApprovers || got[0] != "u0" {
		t.Fatalf("got %v, %v; want %d people, reviewer accounts left out", got, err, MaxApprovers)
	}
}

func TestApproversRefusedRead(t *testing.T) {
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"message":"Forbidden"}`, http.StatusForbidden)
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
	got, err := c.Approvers(context.Background(), "o", "r")
	if err == nil || got != nil {
		t.Fatalf("got %v, %v; want an error and no list (not known, not 0)", got, err)
	}
}
