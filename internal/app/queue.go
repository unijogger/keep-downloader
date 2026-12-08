package app

import "sync"

// maxSaves 是同时进行的保存数。一次选了很多条保存时, 其余的排队, 按开始保存的先后轮到:
// 一起开始的话每条都慢, 视频还会同时开出许多 yt-dlp 与 ffmpeg。
const maxSaves = 3

// saveQueue 让保存按先后排队, 同时最多进行 max 条。
type saveQueue struct {
	mu      sync.Mutex
	max     int
	running int
	waiting []chan struct{} // 先来的在前
}

func newSaveQueue(max int) *saveQueue { return &saveQueue{max: max} }

// enter 排进队里, 返回的通道关闭时轮到这一条。有空位时通道已经关闭。
// 轮到之后保存完要调用 leave; 没开始就不保存了 (排队时取消) 要调用 abandon。
func (q *saveQueue) enter() chan struct{} {
	q.mu.Lock()
	defer q.mu.Unlock()
	ch := make(chan struct{})
	if q.running < q.max {
		q.running++
		close(ch)
	} else {
		q.waiting = append(q.waiting, ch)
	}
	return ch
}

// leave 让出位置: 有排队的就直接交给排在最前面的。
func (q *saveQueue) leave() {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.waiting) > 0 {
		next := q.waiting[0]
		q.waiting = q.waiting[1:]
		close(next)
		return
	}
	q.running--
}

// abandon 放弃排队: 还在队里就移出; 已经轮到了, 就把位置让出去。
func (q *saveQueue) abandon(ch chan struct{}) {
	q.mu.Lock()
	for i, w := range q.waiting {
		if w == ch {
			q.waiting = append(q.waiting[:i], q.waiting[i+1:]...)
			q.mu.Unlock()
			return
		}
	}
	q.mu.Unlock()
	q.leave()
}
