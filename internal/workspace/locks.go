package workspace

import (
	"fmt"
	"sync"

	"github.com/IEP/workbench/internal/apperr"
)

// TempSuffix ends the name of the temporary table a rebuild fills and swaps in (<table>__refresh). No
// table or analysis may be given such a name, and listings leave them out.
const TempSuffix = "__refresh"

// TableLocks allow one rebuild at a time per table: refreshes and analysis updates build a temporary
// table and swap it in, and two at once would drop each other's temporary table. In-process: one server
// owns the data directory (DuckDB locks each workspace's database file to the process that opened it).
type TableLocks struct {
	mu   sync.Mutex
	held map[string]bool
}

// NewTableLocks is an empty lock table; the server shares one across all workspaces.
func NewTableLocks() *TableLocks { return &TableLocks{held: map[string]bool{}} }

// Acquire takes the lock or refuses (conflict) while another rebuild of the table runs. Call the
// returned function to release it.
func (l *TableLocks) Acquire(workspaceID int64, table string) (release func(), err error) {
	release, ok := l.TryAcquire(workspaceID, table)
	if !ok {
		return nil, apperr.Conflict("'%s' is being refreshed; try again shortly", table)
	}
	return release, nil
}

// TryAcquire takes the lock, or reports false while it's held.
func (l *TableLocks) TryAcquire(workspaceID int64, table string) (release func(), ok bool) {
	key := fmt.Sprintf("%d:%s", workspaceID, table)
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.held[key] {
		return nil, false
	}
	l.held[key] = true
	var once sync.Once
	return func() {
		once.Do(func() {
			l.mu.Lock()
			delete(l.held, key)
			l.mu.Unlock()
		})
	}, true
}
