package packetbridge

import (
	"context"
	"sync"
	"testing"
)

func newLifecycleTestHub(t *testing.T) (*uplinkHub, *Bridge) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	anchor := &Bridge{}
	h := &uplinkHub{key: t.Name(), ctx: ctx, cancel: cancel, capture: &capture{}, refs: 1, bridges: map[*Bridge]bool{anchor: true}}
	hubRegistry.Lock()
	hubRegistry.byGUID[h.key] = h
	hubRegistry.Unlock()
	t.Cleanup(func() {
		hubRegistry.Lock()
		delete(hubRegistry.byGUID, h.key)
		hubRegistry.Unlock()
		cancel()
		h.capture.close()
	})
	return h, anchor
}

func TestHubReservationSurvivesLastAttachedBridgeClose(t *testing.T) {
	h, anchor := newLifecycleTestHub(t)
	reserved := retainRegisteredHub(h.key)
	if reserved != h {
		t.Fatal("未复用已登记的共享出口")
	}
	// 第二台 VM 正在创建监听端点时，第一台 VM 已退出。
	releaseBridgeFromHub(h, anchor)
	if h.ctx.Err() != nil {
		t.Fatal("尚有预留引用时关闭了捕获通道")
	}
	next := &Bridge{}
	attachBridge(reserved, next)
	releaseBridgeFromHub(reserved, next)
	if h.ctx.Err() == nil || retainRegisteredHub(h.key) != nil {
		t.Fatal("最后一个引用退出后未关闭并移除共享出口")
	}
}

func TestHubFailedListenerReleasesOnlyItsReservation(t *testing.T) {
	h, anchor := newLifecycleTestHub(t)
	failed := retainRegisteredHub(h.key)
	pending := retainRegisteredHub(h.key)
	// 监听创建失败，只释放属于本次 Open 的引用。
	releaseBridgeFromHub(failed, nil)
	releaseBridgeFromHub(h, anchor)
	if h.ctx.Err() != nil {
		t.Fatal("失败的监听创建关闭了其他正在启动的桥接")
	}
	releaseBridgeFromHub(pending, nil)
	if h.ctx.Err() == nil {
		t.Fatal("全部监听创建失败后泄露了共享出口")
	}
}

func TestHubConcurrentReservationsAndClose(t *testing.T) {
	h, anchor := newLifecycleTestHub(t)
	const peers = 32
	ready := make(chan struct{}, peers)
	finish := make(chan struct{})
	var wg sync.WaitGroup
	for range peers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			reserved := retainRegisteredHub(h.key)
			ready <- struct{}{}
			<-finish
			b := &Bridge{}
			attachBridge(reserved, b)
			releaseBridgeFromHub(reserved, b)
		}()
	}
	for range peers {
		<-ready
	}
	releaseBridgeFromHub(h, anchor)
	if h.ctx.Err() != nil {
		t.Error("并发启动中的桥接丢失了共享出口")
	}
	close(finish)
	wg.Wait()
	if h.ctx.Err() == nil {
		t.Fatal("并发桥接全部退出后未释放共享出口")
	}
}
