package web

import (
	"fmt"
	"slices"
	"testing"
	"time"
)

// A full cache of one organization's entries keeps another's (#3508).
func TestCopyShareCachesEvictPerOrganization(t *testing.T) {
	t.Parallel()

	sh := &copyShare{ids: newIDCache(), remote: newRemoteCache()}
	h := &workHub{share: sh}
	h.noteID("7", "small/app")
	sh.remote.Put("small/app|builder|standard", remoteSeen{at: time.Unix(1, 0), ok: true})
	for i := 0; i < waitersMax+10; i++ {
		h.noteID(fmt.Sprint("big", i), fmt.Sprintf("big/r%d", i))
	}
	for i := 0; i < ackedMax+10; i++ {
		sh.remote.Put(fmt.Sprintf("big/r%d|builder|standard", i), remoteSeen{})
	}
	if got := sh.reposFor("7"); !slices.Equal(got, []string{"small/app"}) {
		t.Fatalf("other organization's ID entry = %v, want it kept", got)
	}
	if _, ok := sh.remote.Get("small/app|builder|standard"); !ok {
		t.Fatal("other organization's remote mark was evicted")
	}
	if n := sh.ids.Len(); n > waitersMax {
		t.Fatalf("ids hold %d, cap %d", n, waitersMax)
	}
	if n := sh.remote.Len(); n > ackedMax {
		t.Fatalf("remote marks hold %d, cap %d", n, ackedMax)
	}
}
