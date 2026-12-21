package store

import "testing"

func TestWebLookPerUser(t *testing.T) {
	st, _ := openTemp(t)
	defer st.Close()
	hash, err := HashPassword("x")
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]int64{}
	for _, name := range []string{"ann", "ben"} {
		if err := st.UpsertWebUser(name, hash, "user"); err != nil {
			t.Fatal(err)
		}
		u, err := st.GetWebUserByUsername(name)
		if err != nil {
			t.Fatal(err)
		}
		ids[name] = u.ID
	}
	check := func(name, theme, mode string) {
		t.Helper()
		gt, gm, err := st.WebLook(ids[name])
		if err != nil || gt != theme || gm != mode {
			t.Errorf("%s: %q %q %v, want %q %q", name, gt, gm, err, theme, mode)
		}
	}
	check("ann", "", "")
	for _, l := range [][2]string{{"iris", "dark"}, {"rose", "light"}} {
		if err := st.SetWebLook(ids["ann"], l[0], l[1]); err != nil {
			t.Fatal(err)
		}
		check("ann", l[0], l[1])
	}
	check("ben", "", "")
	if err := st.DeleteWebUser(ids["ann"]); err != nil {
		t.Fatal(err)
	}
	check("ann", "", "")
}

// Paging groups made before v0.2.4beta have no codec column.
func TestPagingCodecAddedToOldDatabase(t *testing.T) {
	st, path := openTemp(t)
	if err := st.CreatePagingGroup(PagingGroup{Name: "All", Code: "80", Mode: "multicast", MulticastAddress: "224.0.1.75:10001"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`ALTER TABLE paging_groups DROP COLUMN codec`); err != nil {
		t.Fatal(err)
	}
	st.Close()
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if g, err := st.GetPagingByCode("80"); err != nil || g == nil || g.Codec != PageCodecPCMU || g.MulticastAddress != "224.0.1.75:10001" {
		t.Errorf("%+v %v", g, err)
	}
}

// v0.2.3beta made web_prefs without the refresh interval.
func TestWebRefreshAddedToOldDatabase(t *testing.T) {
	st, path := openTemp(t)
	for _, q := range []string{`DROP TABLE web_prefs`,
		`CREATE TABLE web_prefs (user_id INTEGER PRIMARY KEY, theme TEXT NOT NULL DEFAULT '', mode TEXT NOT NULL DEFAULT '')`,
		`INSERT INTO web_prefs VALUES(1,'iris','dark')`} {
		if _, err := st.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	st.Close()
	for _, set := range []int{0, 30} {
		st, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		if n, err := st.WebRefresh(1); err != nil || (set == 0 && n != DefaultWebRefresh) || (set == 30 && n != 0) {
			t.Errorf("before setting %d: %d %v", set, n, err)
		}
		if err := st.SetWebRefresh(1, set); err != nil {
			t.Fatal(err)
		}
		if n, err := st.WebRefresh(1); err != nil || n != set {
			t.Errorf("got %d %v, want %d", n, err, set)
		}
		if theme, mode, _ := st.WebLook(1); theme != "iris" || mode != "dark" {
			t.Errorf("lost the look: %q %q", theme, mode)
		}
		st.Close()
	}
}
