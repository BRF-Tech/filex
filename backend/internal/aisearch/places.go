package aisearch

import (
	"context"
	"sync"
)

// Reading the index is the server's own work, whoever asks: placesAll
// questions are ranked at once, and one person has at most placesEach of the
// places, so nobody waits because of one person's questions alone.
const (
	placesAll  = 4
	placesEach = 2
)

type places struct {
	all chan struct{}

	mu   sync.Mutex
	each map[int64]*placeOf
}

// placeOf is one person's share; n counts who holds or waits for it.
type placeOf struct {
	c chan struct{}
	n int
}

func newPlaces() *places {
	return &places{all: make(chan struct{}, placesAll), each: map[int64]*placeOf{}}
}

// take waits for a place for person. release gives it back.
func (p *places) take(ctx context.Context, person int64) (release func(), err error) {
	p.mu.Lock()
	own := p.each[person]
	if own == nil {
		own = &placeOf{c: make(chan struct{}, placesEach)}
		p.each[person] = own
	}
	own.n++
	p.mu.Unlock()
	leave := func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		if own.n--; own.n == 0 {
			delete(p.each, person)
		}
	}
	select {
	case own.c <- struct{}{}:
	case <-ctx.Done():
		leave()
		return nil, ctx.Err()
	}
	select {
	case p.all <- struct{}{}:
	case <-ctx.Done():
		<-own.c
		leave()
		return nil, ctx.Err()
	}
	return func() {
		<-p.all
		<-own.c
		leave()
	}, nil
}
