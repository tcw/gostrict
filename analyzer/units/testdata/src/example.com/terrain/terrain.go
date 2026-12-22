// Package terrain is unit-checked.
//
//strict:units
package terrain

type Meters float64

type Point struct {
	Lat, Lon float64 // want `field Point.Lat uses raw float64`
	Elev     Meters
	Samples  []float64 // want `field Point.Samples uses raw float64`
	weight   float64   // unexported: fine
	Count    int       // ints are off by default
}

func Slope(a, b Point) float64 { return 0 } // want `result of exported Slope uses raw float64`

func Climb(p Point, rate float64) Meters { return 0 } // want `parameter of exported Climb uses raw float64`

func Heights(m map[string]*float32) {} // want `parameter of exported Heights uses raw float32`

func helper(x float64) float64 { return x } // unexported: fine

type grid struct{}

func (grid) Cell(x float64) {} // unexported receiver: fine

func (p *Point) Scale(f float64) {} // want `parameter of exported Scale uses raw float64`

// Ratio is dimensionless.
//
//strict:allow units a ratio has no unit
func Ratio(a, b Meters) float64 { return float64(a / b) }

func Sum(xs ...float64) {} // want `parameter of exported Sum uses raw float64`

func Each(f func(float64)) {} // want `parameter of exported Each uses raw float64`

type Mover interface {
	Move(dist float64) float64 // want `parameter of exported Mover.Move uses raw float64` `result of exported Mover.Move uses raw float64`
	Stop(at Meters)
	hidden(x float64)
	Scale(f float64) //strict:allow units a factor has no unit
}

type Number interface{ ~float64 } // a constraint, not a value: fine

type Grid []float64 // want `exported type Grid uses raw float64`

type Track []Meters

type Curve func(at Meters) float64 // want `exported type Curve uses raw float64`

type Feed chan float64 // want `exported type Feed uses raw float64`

type Raw = float64 // reported where it is used

func Use(r Raw) {} // want `parameter of exported Use uses raw float64`

type Weights []float64 //strict:allow units weights have no unit

type profile []float64 // unexported: fine

var Speed float64 // want `exported var Speed uses raw float64`

var Start, limit = Meters(1), 2.0 // unexported or a unit: fine

var Box struct{ W, h float64 } // want `exported var Box uses raw float64`

const Max float64 = 3 // want `exported const Max uses raw float64`

const Half = 0.5 // untyped: takes the unit of where it is used
