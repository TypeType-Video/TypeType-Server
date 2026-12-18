package api

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

// testPace is the real line, a thousand times faster.
var testPace = feedPace{start: 4000, top: 8000, low: 500, step: 2, hold: 30 * time.Millisecond, longest: 480 * time.Millisecond}

// refusingYoutube answers up to burst requests at once and refills at perSecond, then refuses, as YouTube does with one address.
type refusingYoutube struct {
	mu                     sync.Mutex
	burst, perSecond, left float64
	at                     time.Time
	answered               map[string]bool
	refused                int
}

func (y *refusingYoutube) ask(url string) bool {
	y.mu.Lock()
	defer y.mu.Unlock()
	if y.answered[url] {
		return false
	}
	now := time.Now()
	y.left = min(y.burst, y.left+now.Sub(y.at).Seconds()*y.perSecond)
	y.at = now
	if y.left < 1 {
		y.refused++
		return true
	}
	y.left--
	y.answered[url] = true
	return false
}

func TestALineOfThousandsOfChannelsIsAskedWithFewRefusals(t *testing.T) {
	y := &refusingYoutube{burst: 50, perSecond: 400, left: 50, at: time.Now(), answered: map[string]bool{}}
	q := newFeedQueue(20, testPace, y.ask)
	const users, each = 100, 30
	var wg sync.WaitGroup
	for u := range users {
		var urls []string
		for c := range each {
			urls = append(urls, fmt.Sprint("channel", (u*each/2+c)%(users*each/2)))
		}
		user := fmt.Sprint("user", u)
		wg.Go(func() {
			for range 200 {
				<-q.put(user, urls)
				y.mu.Lock()
				var left []string
				for _, c := range urls {
					if !y.answered[c] {
						left = append(left, c)
					}
				}
				y.mu.Unlock()
				if urls = left; len(urls) == 0 {
					return
				}
				time.Sleep(20 * time.Millisecond)
			}
			t.Errorf("%s still waits for %d channels", user, len(urls))
		})
	}
	wg.Wait()
	t.Logf("%d requests refused", y.refused)
	if len(y.answered) != users*each/2 || y.refused > 60 {
		t.Fatalf("%d channels answered, %d requests refused", len(y.answered), y.refused)
	}
}

func TestASmallAccountDoesNotWaitBehindALargeOne(t *testing.T) {
	var mu sync.Mutex
	asked := 0
	q := newFeedQueue(1, testPace, func(string) bool { mu.Lock(); defer mu.Unlock(); asked++; return false })
	var large []string
	for i := range 2000 {
		large = append(large, fmt.Sprint("large", i))
	}
	all := q.put("large", large)
	<-q.put("small", []string{"a", "b", "c"})
	mu.Lock()
	n := asked
	mu.Unlock()
	if n > 100 {
		t.Fatalf("three channels came after %d others", n)
	}
	q.drop("large")
	<-all
}

func TestARefusalStopsTheLine(t *testing.T) {
	var mu sync.Mutex
	asked := 0
	q := newFeedQueue(4, feedPace{start: 1000, top: 1000, low: 100, hold: time.Hour, longest: time.Hour}, func(string) bool { mu.Lock(); defer mu.Unlock(); asked++; return true })
	var urls []string
	for i := range 500 {
		urls = append(urls, fmt.Sprint("c", i))
	}
	<-q.put("user", urls)
	<-q.put("another", urls)
	time.Sleep(30 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if asked > 8 {
		t.Fatalf("%d requests after the first refusal", asked)
	}
}
