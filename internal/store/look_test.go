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
