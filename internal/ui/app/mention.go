package app

import (
	"context"
	"time"

	"github.com/quanticstudios/pitwall/internal/gitstat"
)

// mentionFresh is how long a folder's listing serves the composer's @
// mentions before the next query lists it again.
const mentionFresh = 30 * time.Second

// maxMentionRows bounds the matches an @ query ranks.
const maxMentionRows = 50

// mentionList is a chat folder's files and folders for @ mentions,
// listed off the UI goroutine, and the matches for the last query.
type mentionList struct {
	paths []string // nil until the first listing is in
	done  chan pathList
	at    time.Time // when the last listing started
	query string
	rows  []string
}

// mentions is chatin.Env.Mentions for a chat in dir: git's tracked and
// untracked, not ignored files there, as the path picker lists them, and
// their folders. Nil for a chat on another machine or with no folder.
func (u *ui) mentions(dir string) func(string) []string {
	if dir == "" || curHost() != "" {
		return nil // ponytail: a host's files would need a proto request
	}
	return func(q string) []string {
		if u.mentionLists == nil {
			u.mentionLists = map[string]*mentionList{}
		}
		l := u.mentionLists[dir]
		if l == nil {
			l = &mentionList{}
			u.mentionLists[dir] = l
		}
		if l.done != nil {
			select {
			case r := <-l.done:
				l.done, l.paths, l.query = nil, withFolders(r.files), "\x00"
			default:
			}
		}
		if l.done == nil && time.Since(l.at) > mentionFresh {
			done := make(chan pathList, 1)
			l.done, l.at = done, time.Now()
			invalidate := u.invalidate
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				files, err := listPaths(ctx, dir)
				done <- pathList{files, err}
				if invalidate != nil {
					invalidate()
				}
			}()
		}
		if l.paths == nil {
			return nil
		}
		if q != l.query {
			l.query, l.rows = q, rankMentions(l.paths, q)
		}
		return l.rows
	}
}

// withFolders is files, sorted, with each folder they are in as a path
// ending in a slash.
func withFolders(files []string) []string { return gitstat.WithFolders(files) }

// rankMentions is the paths an @ query names, best first.
func rankMentions(paths []string, q string) []string {
	return gitstat.RankMentions(paths, q, maxMentionRows)
}
