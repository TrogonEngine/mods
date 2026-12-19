package rigs

import "math"

// Matrix uses column-major storage, translation at 12..14 and column vectors.
type Matrix [16]float32

type vector [3]float64
type quat [4]float64 // x, y, z, w

// Positive uniform scales keep the hierarchy and its inverse representable
// without shear. Work in float64 until exporting the palette.
type transform struct {
	p vector
	q quat
	s float64
}

func (a quat) mul(b quat) quat {
	return quat{
		a[3]*b[0] + a[0]*b[3] + a[1]*b[2] - a[2]*b[1],
		a[3]*b[1] - a[0]*b[2] + a[1]*b[3] + a[2]*b[0],
		a[3]*b[2] + a[0]*b[1] - a[1]*b[0] + a[2]*b[3],
		a[3]*b[3] - a[0]*b[0] - a[1]*b[1] - a[2]*b[2],
	}.unit()
}

func (q quat) unit() quat {
	n := math.Sqrt(q[0]*q[0] + q[1]*q[1] + q[2]*q[2] + q[3]*q[3])
	for i := range q {
		q[i] /= n
	}
	return q
}

func rotation(pitch, yaw, roll float64) quat {
	axis := func(i int, degrees float64) quat {
		var q quat
		q[i], q[3] = math.Sincos(degrees * math.Pi / 360)
		return q
	}
	return axis(1, yaw).mul(axis(0, pitch)).mul(axis(2, roll))
}

func (q quat) rotate(v vector) vector {
	x, y, z, w := q[0], q[1], q[2], q[3]
	tx, ty, tz := 2*(y*v[2]-z*v[1]), 2*(z*v[0]-x*v[2]), 2*(x*v[1]-y*v[0])
	return vector{v[0] + w*tx + y*tz - z*ty, v[1] + w*ty + z*tx - x*tz, v[2] + w*tz + x*ty - y*tx}
}

func (a transform) mul(b transform) transform {
	p := a.q.rotate(b.p)
	for i := range p {
		p[i] = a.p[i] + a.s*p[i]
	}
	return transform{p, a.q.mul(b.q), a.s * b.s}
}

func (a transform) inverse() transform {
	q := quat{-a.q[0], -a.q[1], -a.q[2], a.q[3]}
	p := q.rotate(a.p)
	for i := range p {
		p[i] /= -a.s
	}
	return transform{p, q, 1 / a.s}
}

func (a transform) matrix() Matrix {
	var m Matrix
	for i := range 3 {
		var axis vector
		axis[i] = a.s
		for j, v := range a.q.rotate(axis) {
			m[i*4+j] = float32(v)
		}
		m[12+i] = float32(a.p[i])
	}
	m[15] = 1
	return m
}

func mix(a, b transform, t float64) transform {
	var dot float64
	for i := range a.q {
		dot += a.q[i] * b.q[i]
	}
	if dot < 0 {
		dot = -dot
		for i := range b.q {
			b.q[i] = -b.q[i]
		}
	}
	// For nearly coincident orientations use normalized linear interpolation.
	left, right := 1-t, t
	if dot < .9995 {
		theta := math.Acos(dot)
		left, right = math.Sin((1-t)*theta), math.Sin(t*theta)
	}
	for i := range a.q {
		a.q[i] = left*a.q[i] + right*b.q[i]
	}
	a.q = a.q.unit()
	for i := range a.p {
		a.p[i] += t * (b.p[i] - a.p[i])
	}
	a.s += t * (b.s - a.s)
	return a
}
