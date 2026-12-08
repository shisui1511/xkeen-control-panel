package routerprofile

import "sync"

const (
	OperationPing      = "ping"
	OperationSpeedtest = "speedtest"
)

type Operation struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

// Guard сериализует тяжёлые операции. Допуск берут до замка жизненного цикла ядра.
type Guard struct {
	mu      sync.Mutex
	current Operation
	publish func(string)
}

func NewGuard(publish func(string)) *Guard {
	return &Guard{publish: publish}
}

func (g *Guard) Snapshot() Operation {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.current
}

// TryAcquire возвращает идемпотентный release либо операцию, занявшую допуск.
func (g *Guard) TryAcquire(kind, id string) (func(), Operation) {
	g.mu.Lock()
	if current := g.current; current.Kind != "" {
		g.mu.Unlock()
		return nil, current
	}
	g.current = Operation{Kind: kind, ID: id}
	g.mu.Unlock()
	g.notify()
	return sync.OnceFunc(func() {
		g.mu.Lock()
		g.current = Operation{}
		g.mu.Unlock()
		g.notify()
	}), Operation{}
}

func (g *Guard) notify() {
	if g.publish != nil {
		g.publish("heavy")
	}
}
