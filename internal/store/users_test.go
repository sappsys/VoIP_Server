package store

import (
	"path/filepath"
	"sync"
	"testing"
)

func openTemp(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "pbx.db")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st, path
}

func TestSyncConfigUserKeepsChangedPassword(t *testing.T) {
	st, _ := openTemp(t)
	check := func(step, password, role string) {
		t.Helper()
		u, err := st.GetWebUserByUsername("admin")
		if err != nil || u == nil || !CheckPassword(u.PasswordHash, password) || u.Role != role {
			t.Fatalf("%s: user %+v %v", step, u, err)
		}
	}
	sync := func(password, role string) {
		t.Helper()
		if err := st.SyncConfigUser("admin", password, role); err != nil {
			t.Fatal(err)
		}
	}
	sync("from-file", "admin")
	check("first start", "from-file", "admin")

	hash, _ := HashPassword("from-ui")
	if err := st.UpsertWebUser("admin", hash, "admin"); err != nil {
		t.Fatal(err)
	}
	sync("from-file", "admin")
	check("restart", "from-ui", "admin")

	sync("new-in-file", "user")
	check("entry changed", "new-in-file", "user")
}

func TestReopenWhileInUse(t *testing.T) {
	st, path := openTemp(t)
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 50 {
				_, _ = st.ListHuntGroups() // may fail while the database is replaced
			}
		}()
	}
	for range 5 {
		if err := st.Reopen(path); err != nil {
			t.Fatal(err)
		}
	}
	wg.Wait()
	if _, err := st.ListHuntGroups(); err != nil {
		t.Fatal(err)
	}
}
