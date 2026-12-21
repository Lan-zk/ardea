package views

import (
	"math"
)

// MapPhysicsConfig tunes the Obsidian-style force-directed layout.
type MapPhysicsConfig struct {
	RepelForce   float32 // 0.3..3.0 (default 1.0)
	LinkForce    float32 // 0.3..2.5 (default 1.0)
	LinkDistance float32 // 30..160 (default 68)
	CenterForce  float32 // 0.01..0.25 (default 0.06)
	ClusterForce float32 // 0.0..0.3 (default 0.08)
}

// DefaultMapPhysics returns balanced Obsidian-like force constants.
func DefaultMapPhysics() MapPhysicsConfig {
	return MapPhysicsConfig{
		RepelForce:   1.25,
		LinkForce:    1.0,
		LinkDistance: 84,
		CenterForce:  0.06,
		ClusterForce: 0.08,
	}
}

type bhNode struct {
	cx, cy, half float32
	mass         float32
	comX, comY   float32
	bodyIdx      int // >=0 leaf, -1 empty, -2 internal
	children     [4]*bhNode
}

func (q *bhNode) insert(idx int, x, y, mass float32, depth int) {
	if q.bodyIdx == -1 {
		q.bodyIdx = idx
		q.mass = mass
		q.comX = x
		q.comY = y
		return
	}
	if depth >= 16 {
		total := q.mass + mass
		if total > 0 {
			q.comX = (q.comX*q.mass + x*mass) / total
			q.comY = (q.comY*q.mass + y*mass) / total
			q.mass = total
		}
		return
	}
	if q.bodyIdx >= 0 {
		oldIdx := q.bodyIdx
		oldX, oldY, oldMass := q.comX, q.comY, q.mass
		q.bodyIdx = -2
		q.subdivideAndInsert(oldIdx, oldX, oldY, oldMass, depth)
	}
	total := q.mass + mass
	if total > 0 {
		q.comX = (q.comX*q.mass + x*mass) / total
		q.comY = (q.comY*q.mass + y*mass) / total
		q.mass = total
	}
	q.subdivideAndInsert(idx, x, y, mass, depth)
}

func (q *bhNode) subdivideAndInsert(idx int, x, y, mass float32, depth int) {
	quad := 0
	if x >= q.cx {
		quad |= 1
	}
	if y >= q.cy {
		quad |= 2
	}
	if q.children[quad] == nil {
		h := q.half * 0.5
		ox := q.cx - h
		if quad&1 != 0 {
			ox = q.cx + h
		}
		oy := q.cy - h
		if quad&2 != 0 {
			oy = q.cy + h
		}
		q.children[quad] = &bhNode{cx: ox, cy: oy, half: h, bodyIdx: -1}
	}
	q.children[quad].insert(idx, x, y, mass, depth+1)
}

func (q *bhNode) repelForce(idx int, x, y, kRepel, theta float32, fx, fy *float32) {
	if q == nil || q.bodyIdx == -1 || q.mass <= 0 {
		return
	}
	if q.bodyIdx == idx {
		return
	}
	dx := x - q.comX
	dy := y - q.comY
	distSq := dx*dx + dy*dy
	if q.bodyIdx >= 0 || (2*q.half)*(2*q.half) < theta*theta*distSq {
		if distSq < 4.0 {
			// Deterministic tiny jitter to break exact overlap.
			angle := float32((idx%17)+1) * 0.37
			dx = float32(math.Cos(float64(angle))) * 2.0
			dy = float32(math.Sin(float64(angle))) * 2.0
			distSq = 4.0
		}
		invDist := float32(1.0 / math.Sqrt(float64(distSq)))
		f := kRepel * q.mass / distSq
		if f > 28 {
			f = 28
		}
		*fx += dx * invDist * f
		*fy += dy * invDist * f
		return
	}
	for _, ch := range q.children {
		if ch != nil {
			ch.repelForce(idx, x, y, kRepel, theta, fx, fy)
		}
	}
}

// InitGraphLayout assigns deterministic community-grouped initial coordinates so
// topics start separated instead of overlapping at (0,0).
func InitGraphLayout(nodes []MapNode, edges []MapEdge) {
	n := len(nodes)
	if n == 0 {
		return
	}
	clusterCounts := make(map[int]int)
	for i := range nodes {
		clusterCounts[nodes[i].Cluster]++
	}
	numClusters := len(clusterCounts)
	if numClusters < 1 {
		numClusters = 1
	}

	clusterOrder := make(map[int]int, numClusters)
	idx := 0
	for i := range nodes {
		c := nodes[i].Cluster
		if _, ok := clusterOrder[c]; !ok {
			clusterOrder[c] = idx
			idx++
		}
	}

	ringR := float64(140) + float64(math.Sqrt(float64(n)))*16.0
	if numClusters == 1 {
		ringR = 0
	}
	clusterSeen := make(map[int]int)
	goldenAngle := math.Pi * (3.0 - math.Sqrt(5.0))
	for i := range nodes {
		c := nodes[i].Cluster
		cIdx := clusterOrder[c]
		cAngle := 2.0 * math.Pi * float64(cIdx) / float64(numClusters)
		cx := ringR * math.Cos(cAngle)
		cy := ringR * math.Sin(cAngle)

		k := clusterSeen[c]
		clusterSeen[c] = k + 1
		localR := 18.0 * math.Sqrt(float64(k+1))
		theta := float64(k+1) * goldenAngle
		nodes[i].X = float32(cx + localR*math.Cos(theta))
		nodes[i].Y = float32(cy + localR*math.Sin(theta))
		nodes[i].VX = 0
		nodes[i].VY = 0
	}
	_ = edges
}

// StepGraphPhysics performs one Barnes-Hut force-directed relaxation tick.
func StepGraphPhysics(nodes []MapNode, edges []MapEdge, cfg MapPhysicsConfig, pinnedIdx int, alpha float32) {
	n := len(nodes)
	if n == 0 {
		return
	}
	if cfg.RepelForce <= 0 {
		cfg.RepelForce = 1.0
	}
	if cfg.LinkForce <= 0 {
		cfg.LinkForce = 1.0
	}
	if cfg.LinkDistance <= 0 {
		cfg.LinkDistance = 68
	}
	if cfg.CenterForce <= 0 {
		cfg.CenterForce = 0.06
	}

	minX, maxX := nodes[0].X, nodes[0].X
	minY, maxY := nodes[0].Y, nodes[0].Y
	indexBySlug := make(map[string]int, n)
	for i := range nodes {
		indexBySlug[nodes[i].Slug] = i
		if nodes[i].X < minX {
			minX = nodes[i].X
		}
		if nodes[i].X > maxX {
			maxX = nodes[i].X
		}
		if nodes[i].Y < minY {
			minY = nodes[i].Y
		}
		if nodes[i].Y > maxY {
			maxY = nodes[i].Y
		}
	}
	half := (maxX - minX)
	if (maxY - minY) > half {
		half = maxY - minY
	}
	half = half*0.55 + 40
	if half < 100 {
		half = 100
	}
	root := &bhNode{
		cx:      (minX + maxX) * 0.5,
		cy:      (minY + maxY) * 0.5,
		half:    half,
		bodyIdx: -1,
	}
	for i := range nodes {
		mass := float32(1.0) + float32(minInt(nodes[i].Degree, 12))*0.15
		root.insert(i, nodes[i].X, nodes[i].Y, mass, 0)
	}

	fx := make([]float32, n)
	fy := make([]float32, n)
	kRepel := 950.0 * cfg.RepelForce

	for i := range nodes {
		root.repelForce(i, nodes[i].X, nodes[i].Y, kRepel, 0.85, &fx[i], &fy[i])
	}

	// Hooke spring forces along edges.
	for _, e := range edges {
		u, okU := indexBySlug[e.From]
		v, okV := indexBySlug[e.To]
		if !okU || !okV || u == v {
			continue
		}
		dx := nodes[v].X - nodes[u].X
		dy := nodes[v].Y - nodes[u].Y
		dist := float32(math.Hypot(float64(dx), float64(dy)))
		if dist < 0.01 {
			dist = 0.01
		}
		target := cfg.LinkDistance
		if nodes[u].Cluster != nodes[v].Cluster {
			target *= 1.35
		}
		strength := 0.08 * cfg.LinkForce
		if e.Kind == "wikilink" {
			strength *= 1.35
		}
		if e.Bidirectional {
			strength *= 1.25
		}
		force := (dist - target) * strength
		ux := dx / dist * force
		uy := dy / dist * force
		fx[u] += ux
		fy[u] += uy
		fx[v] -= ux
		fy[v] -= uy
	}

	// Soft attraction toward cluster centroids + gentle center gravity.
	if cfg.ClusterForce > 0 {
		type sumXY struct {
			x, y  float32
			count float32
		}
		centroids := make(map[int]sumXY)
		for i := range nodes {
			s := centroids[nodes[i].Cluster]
			s.x += nodes[i].X
			s.y += nodes[i].Y
			s.count++
			centroids[nodes[i].Cluster] = s
		}
		for i := range nodes {
			s := centroids[nodes[i].Cluster]
			if s.count > 1 {
				cx := s.x / s.count
				cy := s.y / s.count
				fx[i] += (cx - nodes[i].X) * cfg.ClusterForce * 0.15
				fy[i] += (cy - nodes[i].Y) * cfg.ClusterForce * 0.15
			}
		}
	}

	for i := range nodes {
		if i == pinnedIdx || nodes[i].Pinned {
			nodes[i].VX = 0
			nodes[i].VY = 0
			continue
		}
		fx[i] += -nodes[i].X * cfg.CenterForce
		fy[i] += -nodes[i].Y * cfg.CenterForce

		nodes[i].VX = (nodes[i].VX + fx[i]*alpha) * 0.72
		nodes[i].VY = (nodes[i].VY + fy[i]*alpha) * 0.72

		speed := float32(math.Hypot(float64(nodes[i].VX), float64(nodes[i].VY)))
		maxStep := float32(28.0) * alpha
		if maxStep < 4 {
			maxStep = 4
		}
		if speed > maxStep {
			scale := maxStep / speed
			nodes[i].VX *= scale
			nodes[i].VY *= scale
		}
		nodes[i].X += nodes[i].VX
		nodes[i].Y += nodes[i].VY
	}
}

// RunInitialLayout settles nodes over steps cooling iterations.
func RunInitialLayout(nodes []MapNode, edges []MapEdge, cfg MapPhysicsConfig, steps int) {
	if len(nodes) == 0 || steps <= 0 {
		return
	}
	InitGraphLayout(nodes, edges)
	for s := 0; s < steps; s++ {
		alpha := float32(1.0) - float32(s)/float32(steps)*0.90
		StepGraphPhysics(nodes, edges, cfg, -1, alpha)
	}
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
