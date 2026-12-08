package app

import "testing"

// 排队按先后轮到; 排队时取消的移出队列, 轮到了却不保存的让出位置。
func TestSaveQueue(t *testing.T) {
	q := newSaveQueue(1)
	a, b, c := q.enter(), q.enter(), q.enter()
	if !isClosed(a) || isClosed(b) || isClosed(c) {
		t.Fatal("only the first should start")
	}
	q.abandon(b) // 还在排队时取消
	q.leave()    // a 完成, 轮到 c 而不是 b
	if !isClosed(c) {
		t.Fatal("c should be next")
	}
	q.abandon(c) // 轮到了, 但已经取消
	d := q.enter()
	if !isClosed(d) {
		t.Fatal("the slot c gave up should be free")
	}
	e := q.enter()
	q.leave()
	if !isClosed(e) {
		t.Fatal("e should be next")
	}
	q.leave()
	if q.running != 0 || len(q.waiting) != 0 {
		t.Fatalf("running %d waiting %d", q.running, len(q.waiting))
	}
}
