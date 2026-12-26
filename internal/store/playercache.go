package store

import (
	"context"
	"sync"
	"time"
)

// Players ask for their channel list, the guide and every stream they open
// with the same few queries over all channels. playerCache keeps the
// result per user until the data behind it changes: triggers raise
// player_version on every change to the tables in playerTables, so one
// tiny query tells whether the cache is still current.

// playerCacheIdle is how long the lists of a user are kept after the last
// request, so idle users do not hold on to memory.
const playerCacheIdle = 10 * time.Minute

type playerCache struct {
	mu      sync.Mutex
	version int64     // player_version the shared list was read at
	all     []Channel // all enabled channels in player order; nil until read
	users   map[int64]*playerEntry
	swept   time.Time
}

type playerEntry struct {
	version int64
	prefs   Preferences
	chs     []Channel
	// views are the results of Preferences.Apply: [0] while parental
	// controls are locked, [1] while they are unlocked.
	views [2]*PlayerView
	used  time.Time
}

// playerVersion returns the current value of the change counter.
func (s *Store) playerVersion(ctx context.Context) (int64, error) {
	var n int64
	err := s.queryRow(ctx, `SELECT n FROM player_version WHERE id = 1`).Scan(&n)
	return n, err
}

// PlayerView returns the channels a user's player gets and the user's
// preferences, as Preferences.Apply(UserChannels, now) would. The result
// is shared between requests: callers must not change it.
func (s *Store) PlayerView(ctx context.Context, userID int64, now time.Time) (PlayerView, Preferences, error) {
	version, err := s.playerVersion(ctx)
	if err != nil {
		return PlayerView{}, Preferences{}, err
	}
	c := &s.players
	c.mu.Lock()
	e := c.users[userID]
	if e == nil || e.version != version {
		c.mu.Unlock()
		if e, err = s.loadPlayerEntry(ctx, userID, version); err != nil {
			return PlayerView{}, Preferences{}, err
		}
		c.mu.Lock()
		if c.users == nil {
			c.users = map[int64]*playerEntry{}
		}
		// Keep what another request may have stored meanwhile only when
		// it is newer.
		if old := c.users[userID]; old == nil || old.version <= e.version {
			c.users[userID] = e
		}
	}
	e.used = now
	unlocked := 0
	if e.prefs.Parental.Unlocked(now) {
		unlocked = 1
	}
	v := e.views[unlocked]
	if v == nil {
		applied := e.prefs.Apply(e.chs, now)
		v = &applied
		e.views[unlocked] = v
	}
	prefs := e.prefs
	c.sweep(now)
	c.mu.Unlock()
	return *v, prefs, nil
}

// sweep forgets users that have been idle for a while. c.mu must be held.
func (c *playerCache) sweep(now time.Time) {
	if now.Sub(c.swept) < time.Minute {
		return
	}
	c.swept = now
	for id, e := range c.users {
		if now.Sub(e.used) > playerCacheIdle {
			delete(c.users, id)
		}
	}
}

func (s *Store) loadPlayerEntry(ctx context.Context, userID, version int64) (*playerEntry, error) {
	all, err := s.allPlayerChannels(ctx, version)
	if err != nil {
		return nil, err
	}
	allChannels, cats, err := s.userAccess(ctx, userID)
	if err != nil {
		return nil, err
	}
	var chs []Channel
	if allChannels {
		chs = all
	} else {
		for _, ch := range all {
			if ch.CategoryID != 0 && cats[ch.CategoryID] {
				chs = append(chs, ch)
			}
		}
	}
	prefs, err := s.Preferences(ctx, userID)
	if err != nil {
		return nil, err
	}
	return &playerEntry{version: version, prefs: prefs, chs: chs}, nil
}

// allPlayerChannels returns every enabled channel in the order players
// get them, read once per version.
func (s *Store) allPlayerChannels(ctx context.Context, version int64) ([]Channel, error) {
	c := &s.players
	c.mu.Lock()
	if c.all != nil && c.version == version {
		all := c.all
		c.mu.Unlock()
		return all, nil
	}
	c.mu.Unlock()
	rows, err := s.db.QueryContext(ctx, channelSelect+` WHERE ch.enabled = 1 `+userChannelOrder)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	all := []Channel{}
	for rows.Next() {
		ch, err := scanChannel(rows)
		if err != nil {
			return nil, err
		}
		all = append(all, ch)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	c.mu.Lock()
	if version >= c.version {
		c.all, c.version = all, version
	}
	c.mu.Unlock()
	return all, nil
}

// userAccess returns whether a user's packages include all channels, and
// otherwise the categories they include.
func (s *Store) userAccess(ctx context.Context, userID int64) (bool, map[int64]bool, error) {
	var all bool
	if err := s.db.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM user_packages up JOIN packages p ON p.id = up.package_id
		 WHERE up.user_id = ? AND p.all_channels = 1)`, userID).Scan(&all); err != nil || all {
		return all, nil, err
	}
	ids, err := s.ids(ctx, `SELECT pc.category_id FROM user_packages up
		JOIN package_categories pc ON pc.package_id = up.package_id WHERE up.user_id = ?`, userID)
	if err != nil {
		return false, nil, err
	}
	cats := make(map[int64]bool, len(ids))
	for _, id := range ids {
		cats[id] = true
	}
	return false, cats, nil
}
