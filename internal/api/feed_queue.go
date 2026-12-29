package api

import (
	"slices"
	"sync"
	"time"
)

// feedPace bounds the line: requests per second, what each answer adds to them, and how long a refusal stops it.
type feedPace struct {
	start, top, low, step float64
	hold, longest         time.Duration
}

var youtubeFeedPace = feedPace{start: 4, top: 8, low: 0.5, step: 0.002, hold: 30 * time.Second, longest: 8 * time.Minute}

// feedCalm is how many answers in a row make the next hold short again.
const feedCalm = 30

// feedQueue asks YouTube for the channels of every user's feed, one line for the whole instance: thousands of users
// share one exit address, and a burst gets all of them refused. Users take turns, so a small account never waits behind
// one that follows a thousand channels. A refusal stops the line for a while and halves its pace, which then grows back
// slowly.
type feedQueue struct {
	ask  func(url string) (refused bool)
	pace feedPace

	mu      sync.Mutex
	batches map[string]*feedBatch
	turn    []string
	asking  map[string]bool
	rate    float64
	held    time.Time
	hold    time.Duration
	calm    int
	behind  []string

	slots chan struct{}
	wake  chan struct{}
}

// feedBatch is what one user's feed still needs. done closes when nothing is left, or when the line is held.
type feedBatch struct {
	urls []string
	left map[string]bool
	done chan struct{}
	over bool
}

func newFeedQueue(concurrent int, pace feedPace, ask func(string) bool) *feedQueue {
	q := &feedQueue{ask: ask, pace: pace, batches: map[string]*feedBatch{}, asking: map[string]bool{}, rate: pace.start, hold: pace.hold,
		slots: make(chan struct{}, concurrent), wake: make(chan struct{}, 1)}
	go q.run()
	return q
}

func (b *feedBatch) release() {
	if !b.over {
		b.over = true
		close(b.done)
	}
}

// put replaces what the user waits for, in the order to ask.
func (q *feedQueue) put(user string, urls []string) <-chan struct{} {
	b := &feedBatch{urls: urls, left: make(map[string]bool, len(urls)), done: make(chan struct{})}
	for _, u := range urls {
		b.left[u] = true
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if old := q.batches[user]; old != nil {
		old.release()
	} else {
		q.turn = append(q.turn, user)
	}
	q.batches[user] = b
	if time.Now().Before(q.held) {
		b.release()
	}
	q.signal()
	return b.done
}

// drop forgets a user who left.
func (q *feedQueue) drop(user string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if b := q.batches[user]; b != nil {
		b.release()
		b.urls, b.left = nil, nil
	}
}

func (q *feedQueue) signal() {
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

func (q *feedQueue) run() {
	for {
		q.mu.Lock()
		pause := time.Until(q.held)
		q.mu.Unlock()
		if pause > 0 {
			time.Sleep(pause)
			continue
		}
		q.slots <- struct{}{}
		url, gap, ok := q.next()
		if !ok {
			<-q.slots
			<-q.wake
			continue
		}
		go func() {
			defer func() { <-q.slots }()
			q.finish(url, q.ask(url))
		}()
		time.Sleep(gap)
	}
}

// next takes the first channel of the next user in line that is not being asked already.
func (q *feedQueue) next() (string, time.Duration, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for range len(q.turn) {
		user := q.turn[0]
		q.turn = q.turn[1:]
		b := q.batches[user]
		for len(b.urls) > 0 && !b.left[b.urls[0]] {
			b.urls = b.urls[1:]
		}
		if len(b.urls) == 0 {
			b.release()
			delete(q.batches, user)
			continue
		}
		q.turn = append(q.turn, user)
		for _, u := range b.urls {
			if b.left[u] && !q.asking[u] {
				q.asking[u] = true
				return u, time.Duration(float64(time.Second) / q.rate), true
			}
		}
	}
	return "", 0, false
}

// finish records an answer for every user waiting for it. A refused channel stays in line: the refusal is about the
// exit address, not about the channel.
func (q *feedQueue) finish(url string, refused bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	defer q.signal()
	delete(q.asking, url)
	now := time.Now()
	if refused {
		if now.Before(q.held) {
			return
		}
		q.held, q.calm, q.rate = now.Add(q.hold), 0, max(q.pace.low, q.rate/2)
		q.hold = min(2*q.hold, q.pace.longest)
		for _, b := range q.batches {
			b.release()
		}
		return
	}
	q.rate = min(q.pace.top, q.rate+q.pace.step)
	if q.calm++; q.calm == feedCalm {
		q.hold = q.pace.hold
	}
	for _, b := range q.batches {
		if b.left[url] {
			if delete(b.left, url); len(b.left) == 0 {
				b.release()
			}
		}
	}
}

// later puts a request behind every feed.
func (q *feedQueue) later(url string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if !slices.Contains(q.behind, url) {
		q.behind = append(q.behind, url)
	}
}

// runLater asks for what is behind, one at a time and at the lowest pace, while no feed waits: it shares the address
// the feeds are refused on.
func (q *feedQueue) runLater(ask func(url string) (refused bool)) {
	for range time.Tick(time.Duration(float64(time.Second) / q.pace.low)) {
		q.mu.Lock()
		if len(q.behind) == 0 || len(q.batches) > 0 || time.Now().Before(q.held) {
			q.mu.Unlock()
			continue
		}
		url := q.behind[0]
		q.behind = q.behind[1:]
		q.mu.Unlock()
		refused := ask(url)
		if refused {
			q.later(url)
		}
		q.finish(url, refused)
	}
}
