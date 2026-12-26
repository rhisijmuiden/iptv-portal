package store

import (
	"context"
	"slices"
	"testing"
	"time"
)

// TestPlayerViewFollowsChanges checks that the cached player view always
// equals the uncached computation after each kind of change.
func TestPlayerViewFollowsChanges(t *testing.T) {
	ctx := context.Background()
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.ImportChannels(ctx, []ImportEntry{
		{Name: "A", StreamURL: "https://s/a", Group: "North"},
		{Name: "B", StreamURL: "https://s/b", Group: "North"},
		{Name: "C", StreamURL: "https://s/c", Group: "East"},
		{Name: "D", StreamURL: "https://s/d"},
		{Kind: KindRadio, Name: "R", StreamURL: "https://s/r", Group: "Radio"},
	}); err != nil {
		t.Fatal(err)
	}
	cats, _ := s.Categories(ctx)
	catID := map[string]int64{}
	for _, c := range cats {
		catID[c.Name] = c.ID
	}
	chs, _ := s.Channels(ctx, ChannelFilter{})
	chID := map[string]int64{}
	for _, c := range chs {
		chID[c.Name] = c.ID
	}
	north, err := s.SavePackage(ctx, Package{Name: "North", CategoryIDs: []int64{catID["North"]}})
	if err != nil {
		t.Fatal(err)
	}
	all, err := s.SavePackage(ctx, Package{Name: "All", AllChannels: true})
	if err != nil {
		t.Fatal(err)
	}
	uid, err := s.SaveUser(ctx, User{Username: "jan", Enabled: true, PackageIDs: []int64{north}}, "secret1")
	if err != nil {
		t.Fatal(err)
	}

	check := func(step string) {
		t.Helper()
		now := time.Now()
		got, gotPrefs, err := s.PlayerView(ctx, uid, now)
		if err != nil {
			t.Fatal(err)
		}
		chs, err := s.UserChannels(ctx, uid)
		if err != nil {
			t.Fatal(err)
		}
		prefs, err := s.Preferences(ctx, uid)
		if err != nil {
			t.Fatal(err)
		}
		want := prefs.Apply(chs, now)
		names := func(cs []Channel) []string {
			var out []string
			for _, c := range cs {
				out = append(out, c.Category+"/"+c.Name)
			}
			return out
		}
		if !slices.Equal(names(got.Channels), names(want.Channels)) || !slices.Equal(names(got.Favourites), names(want.Favourites)) ||
			len(got.Playable) != len(want.Playable) || got.Locked != want.Locked || gotPrefs.FavouritesGroup != prefs.FavouritesGroup {
			t.Errorf("%s: cached view %v fav %v (%d playable, locked %v), want %v fav %v (%d playable, locked %v)", step,
				names(got.Channels), names(got.Favourites), len(got.Playable), got.Locked,
				names(want.Channels), names(want.Favourites), len(want.Playable), want.Locked)
		}
	}

	check("start")
	if err := s.SetChannelEnabled(ctx, chID["B"], false); err != nil {
		t.Fatal(err)
	}
	check("channel disabled")
	if _, err := s.SaveCategory(ctx, Category{ID: catID["North"], Name: "Noord"}); err != nil {
		t.Fatal(err)
	}
	check("category renamed")
	if _, err := s.SavePackage(ctx, Package{ID: north, Name: "North", CategoryIDs: []int64{catID["North"], catID["East"]}}); err != nil {
		t.Fatal(err)
	}
	check("category added to package")
	if _, err := s.SaveUser(ctx, User{ID: uid, Username: "jan", Enabled: true, PackageIDs: []int64{all}}, ""); err != nil {
		t.Fatal(err)
	}
	check("user moved to another package")
	if err := s.SetFavourite(ctx, uid, chID["C"], true); err != nil {
		t.Fatal(err)
	}
	check("favourite added")
	if err := s.SetFavouritesGroup(ctx, uid, false); err != nil {
		t.Fatal(err)
	}
	check("favourites group off")
	if err := s.SetCategoryHidden(ctx, uid, catID["East"], true); err != nil {
		t.Fatal(err)
	}
	check("group hidden")
	if err := s.SetCategoryOrder(ctx, uid, []int64{catID["Radio"], catID["East"], catID["North"]}); err != nil {
		t.Fatal(err)
	}
	check("groups reordered")
	if err := s.SetCategoryLocked(ctx, uid, catID["North"], true); err != nil {
		t.Fatal(err)
	}
	check("group locked")
	until := time.Now().Add(300 * time.Millisecond)
	if err := s.SetUnlockedUntil(ctx, uid, &until); err != nil {
		t.Fatal(err)
	}
	check("unlocked")
	time.Sleep(400 * time.Millisecond)
	check("unlock expired")
	if err := s.DeleteChannel(ctx, chID["C"]); err != nil {
		t.Fatal(err)
	}
	check("favourite channel deleted")
	if err := s.DeleteCategory(ctx, catID["North"]); err != nil {
		t.Fatal(err)
	}
	check("category deleted")
	if err := s.DeletePackage(ctx, all); err != nil {
		t.Fatal(err)
	}
	check("package deleted")
}

func TestSettingsCacheReturnsCopies(t *testing.T) {
	ctx := context.Background()
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.AddEPGURL(ctx, "https://a.example/guide.xml"); err != nil {
		t.Fatal(err)
	}
	st, _ := s.Settings(ctx)
	st.EPGURLs[0] = "changed"
	st.PortalName = "changed"
	again, _ := s.Settings(ctx)
	if again.EPGURLs[0] != "https://a.example/guide.xml" || again.PortalName == "changed" {
		t.Fatalf("cached settings were changed through a copy: %+v", again)
	}
	if _, err := s.AddEPGURL(ctx, "https://b.example/guide.xml"); err != nil {
		t.Fatal(err)
	}
	if again, _ := s.Settings(ctx); len(again.EPGURLs) != 2 {
		t.Fatalf("settings not refreshed after a change: %v", again.EPGURLs)
	}
}

func TestCountChannels(t *testing.T) {
	ctx := context.Background()
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if c, err := s.CountChannels(ctx); err != nil || c != (ChannelCounts{}) {
		t.Fatalf("empty: %+v %v", c, err)
	}
	s.ImportChannels(ctx, []ImportEntry{{Name: "A", StreamURL: "https://s/a"}, {Name: "B", StreamURL: "https://s/b"},
		{Kind: KindRadio, Name: "R", StreamURL: "https://s/r"}})
	chs, _ := s.Channels(ctx, ChannelFilter{})
	for _, c := range chs {
		if c.Name == "B" {
			s.SetChannelEnabled(ctx, c.ID, false)
		}
	}
	if c, err := s.CountChannels(ctx); err != nil || c != (ChannelCounts{TV: 2, EnabledTV: 1, Radio: 1}) {
		t.Fatalf("got %+v %v", c, err)
	}
}

// TestSettingsSeeOtherProcesses checks that a change written by another
// connection (the CLI) is seen without a restart.
func TestSettingsSeeOtherProcesses(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	server, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	if st, _ := server.Settings(ctx); st.PortalName != DefaultSettings.PortalName {
		t.Fatalf("name %q", st.PortalName)
	}
	cli, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	st, _ := cli.Settings(ctx)
	st.PortalName = "From the CLI"
	if err := cli.SaveSettings(ctx, st); err != nil {
		t.Fatal(err)
	}
	cli.Close()
	if st, _ := server.Settings(ctx); st.PortalName != "From the CLI" {
		t.Fatalf("server still sees %q", st.PortalName)
	}
}
