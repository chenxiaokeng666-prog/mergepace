package listcache

import (
	"fmt"
	"strings"
	"sync"
	"testing"
)

func byPrefix(k string) string { return k[:strings.IndexByte(k, ':')] }

func TestLRUShareProtectsOtherGroups(t *testing.T) {
	t.Parallel()
	c := NewLRU[string, int](10, 3, byPrefix)
	c.Put("b:1", 1)
	c.Put("b:2", 2)
	for i := 0; i < 20; i++ {
		c.Put(fmt.Sprintf("a:%d", i), i)
	}
	if _, ok := c.Get("b:1"); !ok {
		t.Fatal("group b lost an entry when group a filled its share")
	}
	if _, ok := c.Get("b:2"); !ok {
		t.Fatal("group b lost an entry when group a filled its share")
	}
	n := 0
	for i := 0; i < 20; i++ {
		if _, ok := c.Get(fmt.Sprintf("a:%d", i)); ok {
			n++
		}
	}
	if n != 3 {
		t.Fatalf("group a holds %d entries, want its share of 3", n)
	}
}

func TestLRURecentUseProtects(t *testing.T) {
	t.Parallel()
	c := NewLRU[string, int](3, 3, nil)
	c.Put("x:1", 1)
	c.Put("x:2", 2)
	c.Put("x:3", 3)
	c.Get("x:1")
	c.Put("x:4", 4)
	if _, ok := c.Get("x:1"); !ok {
		t.Fatal("recently used entry was evicted")
	}
	if _, ok := c.Get("x:2"); ok {
		t.Fatal("least recently used entry was kept")
	}
}

func TestLRUTotalCapEvictsFromBiggestGroup(t *testing.T) {
	t.Parallel()
	c := NewLRU[string, int](5, 4, byPrefix)
	for i := 0; i < 3; i++ {
		c.Put(fmt.Sprintf("a:%d", i), i)
	}
	c.Put("b:0", 0)
	c.Put("c:0", 0)
	c.Put("d:0", 0) // total full: oldest of the biggest group (a) goes
	if c.Len() != 5 {
		t.Fatalf("len %d, want 5", c.Len())
	}
	if _, ok := c.Get("a:0"); ok {
		t.Fatal("biggest group's oldest entry was kept")
	}
	for _, k := range []string{"a:1", "a:2", "b:0", "c:0", "d:0"} {
		if _, ok := c.Get(k); !ok {
			t.Fatalf("%s was evicted", k)
		}
	}
}

func TestLRUNeverEmpties(t *testing.T) {
	t.Parallel()
	c := NewLRU[string, int](1, 1, byPrefix)
	c.Put("a:1", 1)
	c.Put("b:1", 2)
	if v, ok := c.Get("b:1"); !ok || v != 2 || c.Len() != 1 {
		t.Fatalf("got %v %v len %d", v, ok, c.Len())
	}
}

func TestLRUPutUpdatesAndDelete(t *testing.T) {
	t.Parallel()
	c := NewLRU[string, int](4, 2, byPrefix)
	c.Put("a:1", 1)
	c.Put("a:1", 9)
	if v, _ := c.Get("a:1"); v != 9 || c.Len() != 1 {
		t.Fatalf("got %d len %d", v, c.Len())
	}
	c.Delete("a:1")
	c.Delete("a:1")
	if _, ok := c.Get("a:1"); ok || c.Len() != 0 {
		t.Fatal("entry not deleted")
	}
}

func TestLRUParallel(t *testing.T) {
	t.Parallel()
	c := NewLRU[string, int](50, 10, byPrefix)
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 500; i++ {
				k := fmt.Sprintf("g%d:%d", g, i%30)
				c.Put(k, i)
				c.Get(k)
				if i%7 == 0 {
					c.Delete(k)
				}
			}
		}()
	}
	wg.Wait()
	if n := c.Len(); n > 50 {
		t.Fatalf("len %d over the cap of 50", n)
	}
}

func TestLRUDeleteFunc(t *testing.T) {
	t.Parallel()

	c := NewLRU[string, int](10, 10, func(k string) string { return k[:1] })
	for _, k := range []string{"a1", "a2", "b1"} {
		c.Put(k, 1)
	}
	c.DeleteFunc(func(k string) bool { return k[0] == 'a' })
	if _, ok := c.Get("a1"); ok || c.Len() != 1 {
		t.Fatalf("len %d after deleting the a keys; want 1", c.Len())
	}
	if _, ok := c.Get("b1"); !ok {
		t.Error("b1 was deleted")
	}
}

func TestLRURangeVisitsAllWithoutUse(t *testing.T) {
	t.Parallel()
	c := NewLRU[string, int](2, 2, nil)
	c.Put("x:1", 1)
	c.Put("x:2", 2)
	seen := map[string]int{}
	c.Range(func(k string, v int) bool { seen[k] = v; return true })
	if len(seen) != 2 || seen["x:1"] != 1 || seen["x:2"] != 2 {
		t.Fatalf("Range saw %v", seen)
	}
	n := 0
	c.Range(func(string, int) bool { n++; return false })
	if n != 1 {
		t.Fatalf("Range went on after false: %d calls", n)
	}
	c.Put("x:3", 3) // x:1 is still the least recently used: Range didn't touch it
	if _, ok := c.Get("x:1"); ok {
		t.Fatal("Range marked an entry used")
	}
}
