package ingest

import (
	"container/list"
	"strconv"
	"strings"
	"sync"

	"github.com/IEP/workbench/internal/ingest/excel"
)

// gridCache keeps a few parsed sample grids so tweaking options doesn't re-read the workbook each time.
type gridCache struct {
	mu    sync.Mutex
	size  int
	order *list.List // of string keys, most recent first
	items map[string]*list.Element
	grids map[string]excel.Grid
}

func newGridCache(size int) *gridCache {
	return &gridCache{size: size, order: list.New(), items: map[string]*list.Element{}, grids: map[string]excel.Grid{}}
}

// get is a sheet's sample grid, read from the workbook on a miss.
func (c *gridCache) get(draftID, path string, sheet int) (excel.Grid, error) {
	key := draftID + ":" + strconv.Itoa(sheet)
	c.mu.Lock()
	if e, ok := c.items[key]; ok {
		c.order.MoveToFront(e)
		g := c.grids[key]
		c.mu.Unlock()
		return g, nil
	}
	c.mu.Unlock()
	g, err := excel.ReadGrid(path, sheet, excel.SampleRows)
	if err != nil {
		return g, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.items[key]; ok {
		c.order.MoveToFront(e)
	} else {
		c.items[key] = c.order.PushFront(key)
	}
	c.grids[key] = g
	for c.order.Len() > c.size {
		last := c.order.Back()
		k, _ := last.Value.(string) // the list holds only keys
		c.order.Remove(last)
		delete(c.items, k)
		delete(c.grids, k)
	}
	return g, nil
}

// forget drops a draft's grids.
func (c *gridCache) forget(draftID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, e := range c.items {
		if strings.HasPrefix(k, draftID+":") {
			c.order.Remove(e)
			delete(c.items, k)
			delete(c.grids, k)
		}
	}
}
