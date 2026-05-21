package main

import (
	"fmt"
	"os"
	"slices"
	"time"

	"github.com/phil-mansfield/chimera/geom"
	"github.com/phil-mansfield/chimera/hdf5"
	"github.com/phil-mansfield/chimera/io"
	"github.com/phil-mansfield/chimera/thread"
)

const (
	InputBase  = "/sdf/home/p/phil1/misc/chinchilla"
	OutputBase = "/sdf/home/p/phil1/misc/aria_targets/bboxes"
)

var (
	ParticlePaths = map[string]string{
		"L250_N512":  "L250_N512/output/snapdir_099/snapshot_099.%d",
		"L250_N1024": "L250_N1024/output/snapdir_099/snapshot_099.%d",
		"L250_N2048": "L250_N2048/snapshots/snapdir_099/snapshot_099.%d",

		"L125_N2048":         "L125_N2048/output/snapdir_099/snapshot_099.%d",
		"L125_N1024-soft1.0": "L125_N1024_tests/soft1.0/output/snapdir_099/snapshot_099.%d",
	}

	ICPaths = map[string]string{
		"L250_N2048": "L250_N2048/ics/ics/ics.%d",
		"L125_N2048": "L125_N2048/ics/ics/ics.%d",
	}

	SimSizes = map[string]int{
		"L250_N512":  1 << 27,
		"L250_N1024": 1 << 30,
		"L250_N2048": 1 << 33,

		"L125_N1024-soft1.0": 1 << 30,
		"L125_N2048":         1 << 33,
	}

	BoxWidths = map[string]float32{
		"L250_N512":  250.0,
		"L250_N1024": 250.0,
		"L250_N2048": 250.0,

		"L125_N1024-soft1.0": 125.0,
		"L125_N2048":         125.0,
	}

	BoxIDWidths = map[string]int64{
		"L250_N512":  512,
		"L250_N1024": 1024,
		"L250_N2048": 2048,

		"L125_N1024-soft1.0": 1024,
		"L125_N2048":         2048,
	}
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintf(os.Stderr, "Must supply name of target simulation\n")
		os.Exit(1)
	}
	simName := os.Args[1]
	L := BoxWidths[simName]
	N := BoxIDWidths[simName]

	nTot := SimSizes[simName]
	files := GetFiles(ParticlePaths[simName])
	//icFiles := GetFiles(ICPaths[simName])

	//xIC, err := ReadByID(nTot, icFiles)
	xIC, err := ReadByID(nTot, files)
	if err != nil {
		panic(err.Error())
	}

	x, rvir, mvir := ReadHaloes(simName)
	ok := func(i int) bool { return mvir[i] > 1e12 && mvir[i] < 1.1e12 }
	x, rvir, mvir = Filter(x, ok), Filter(rvir, ok), Filter(mvir, ok)

	origins, spans, idOrigins, idSpans, err := BoundingBoxes(
		files, L, N, xIC, x, rvir, 1.0)

	fmt.Printf("x = %.3f\n", x[:5])
	fmt.Printf("rvir = %.3f\n", rvir[:5])
	fmt.Printf("origins = %.3f\n", origins[:5])
	fmt.Printf("spans = %.3f\n", spans[:5])
	fmt.Printf("idOrigins = %d\n", idOrigins[:5])
	fmt.Printf("idSpans = %d\n", idSpans[:5])
}

type EWrapper struct {
	work   func(int, int) error
	errors []error
}

// ErrorWrapper is a wrapper around a function func(job, worker) err so that
// it takes the form of func(job, worker) needed by thread.WorkerQueue. The
// common usage would look like this:
//
//	wrapper := ErrorWrapper(nWorkers, func(work, job int) error {
//	    err := myWork(work, job)
//	    return err
//	})
//
// WorkerQueue()
func ErrorWrapper(workers int, work func(int, int) error) *EWrapper {
	return &EWrapper{work, make([]error, workers)}
}

func (w *EWrapper) Work(job, worker int) {
	// Stop early if there's an error.
	for i := range w.errors {
		if w.errors[i] != nil {
			return
		}
	}

	w.errors[worker] = w.work(job, worker)
}

func (w *EWrapper) Error() error {
	for i := range w.errors {
		if w.errors[i] != nil {
			return w.errors[i]
		}
	}
	return nil
}

func GetFiles(pathFmt string) []string {
	paths := []string{}
	for {
		path := fmt.Sprintf(pathFmt, len(paths))
		path = fmt.Sprintf("%s/sim_data/%s", InputBase, path)

		_, err := os.Stat(path)
		if err != nil {
			if len(paths) == 0 {
				panic(fmt.Sprintf("Unable to find %s", path))
			}

			return paths
		}

		paths = append(paths, path)
	}
}

func ReadByID(nTot int, files []string) ([][3]float32, error) {
	ti := time.Now()

	x := make([][3]float32, nTot)

	nWorkers := thread.SetThreads(-1)
	workers := make([]ReadByIDWorker, nWorkers)
	for i := range workers {
		workers[i] = ReadByIDWorker{X: x}
	}

	nJobs := len(files)
	wrapper := ErrorWrapper(nWorkers, func(job, worker int) error {
		return workers[worker].Load(files[job])
	})

	fmt.Printf("Workers: %d, Jobs: %d\n", nWorkers, nJobs)

	thread.WorkerQueue(nJobs, nWorkers, wrapper.Work)
	err := wrapper.Error()

	fmt.Printf("Total time: %.2f s\n", time.Since(ti).Seconds())
	return x, err
}

type ReadByIDWorker struct {
	X        [][3]float32
	Names    []string
	JobTimes []float64

	xBuf  [][3]float32
	idBuf []int64
}

func (w *ReadByIDWorker) Load(name string) error {
	ti := time.Now()

	w.Names = append(w.Names, name)

	f := io.OpenGadget2(name, []string{"x", "v", "id64"})
	n := f.N[1]
	w.xBuf = slices.Grow(w.xBuf[:0], n)[:n]
	w.idBuf = slices.Grow(w.idBuf[:0], n)[:n]
	x, id := w.xBuf, w.idBuf

	f.Read("x", 1, x)
	f.Read("id64", 1, id)

	for i := range x {
		w.X[id[i]-1] = x[i]
	}

	w.JobTimes = append(w.JobTimes, time.Since(ti).Seconds())
	return nil
}

type Number interface {
	~int | ~int64 | ~float32 | ~float64
}

func PeriodicDifference[T Number](x1, x2, L T) T {
	dx := x1 - x2
	if dx > L/2 {
		return dx - L
	} else if dx < -L/2 {
		return dx + L
	}
	return dx
}

func Bound[T Number](x, L T) T {
	if x < 0 {
		x += L
	} else if x >= L {
		x -= L
	}
	return x
}

func PointInBBox[T Number](origin, span, point [3]T, L T) bool {
	for dim := range 3 {
		dx := PeriodicDifference(point[dim], origin[dim], L)
		if dx > span[dim] || dx < 0 {
			return false
		}
	}
	return true
}

func UpdateBBox[T Number](origin, span, point [3]T, L T) ([3]T, [3]T) {
	origin2, span2 := origin, span

	for dim := range 3 {
		lim := Bound(origin[dim]+span[dim], L)
		dx1 := PeriodicDifference(origin[dim], point[dim], L)
		dx2 := PeriodicDifference(point[dim], lim, L)

		if dx1 < 0 && dx2 < 0 {
			// Point inside bounding box. Most common condition.
			continue
		} else if dx1 < 0 && dx2 > 0 {
			// Expand bounding box to the right.
			span2[dim] += dx2
		} else if dx1 > 0 && dx2 < 0 {
			// Expand bounding box to the left.
			origin2[dim] -= dx1
			span2[dim] += dx1
			if origin2[dim] < 0 {
				origin2[dim] += L
			}
		} else { // dx1 > 0 && dx2 > 0
			if dx1 > dx2 {
				// Expand bounding box to the left.
				origin2[dim] -= dx1
				span2[dim] += dx1
				if origin2[dim] < 0 {
					origin2[dim] += L
				}
			} else { // dx2 > dx1
				// Exapand bounding box to the right
				span2[dim] += dx2
			}
		}
	}

	return origin2, span2
}

func BBoxVertices[T Number](origin, span [3]T) [][3]T {
	pts := make([][3]T, 8)
	for i := range 8 {
		for dim := range 3 {
			j := (i >> dim) & 1
			pts[i][dim] = origin[dim] + T(j)*span[dim]
		}
	}

	return pts
}

func JoinBBoxes[T Number](origin1, span1, origin2, span2 [3]T, L T) ([3]T, [3]T) {
	origin3, span3 := origin1, span1

	pts := BBoxVertices(origin2, span2)

	for i := range pts {
		origin3, span3 = UpdateBBox(origin1, span1, pts[i], L)
	}

	return origin3, span3
}

func Filter[T any](x []T, f func(int) bool) []T {
	out := []T{}
	for i := range x {
		if f(i) {
			out = append(out, x[i])
		}
	}

	return out
}

func ReadHaloes(simName string) (pos [][3]float32, rvir, mvir []float32) {
	fName := simName
	f, err := hdf5.Open(fName, "r")
	if err != nil {
		panic(err.Error())
	}
	defer f.Close()

	n := f.Dim("x")[0]
	x, y, z := make([]float32, n), make([]float32, n), make([]float32, n)
	rvir, mvir = make([]float32, n), make([]float32, n)
	f.Get("x", &x)
	f.Get("y", &y)
	f.Get("z", &z)
	f.Get("mvir", &mvir)
	f.Get("rvir", &rvir)

	pos = make([][3]float32, n)
	for i := range pos {
		pos[i] = [3]float32{x[i], y[i], z[i]}
	}

	return pos, rvir, mvir
}

func BoundingBoxes(
	files []string,
	L float32, N int64,
	x, hx [][3]float32,
	hr []float32,
	mults float32,
) (origins, spans [][3]float32, IDorigins, IDspans [][3]int64, err error) {

	ti := time.Now()

	nWorkers := thread.SetThreads(-1)
	workers := make([]*ICBoundingBoxesWorker, nWorkers)
	for i := range workers {
		workers[i] = NewICBoundingBoxesWorker(hx, hr, L, N, x)
	}

	nJobs := len(files)
	wrapper := ErrorWrapper(nWorkers, func(job, worker int) error {
		return workers[worker].Work(files[job])
	})

	fmt.Printf("Workers: %d, Jobs: %d\n", nWorkers, nJobs)
	thread.WorkerQueue(nJobs, nWorkers, wrapper.Work)
	if err = wrapper.Error(); err != nil {
		return nil, nil, nil, nil, err
	}

	for i := 1; i < len(workers); i++ {
		workers[0].Merge(workers[i])
	}

	fmt.Printf("Total time: %.2f s\n", time.Since(ti).Seconds())
	w := workers[0]
	return w.Origins, w.Spans, w.IDOrigins, w.IDSpans, nil
}

func NewICBoundingBoxesWorker(
	hx [][3]float32, hr []float32,
	L float32, N int64,
	x [][3]float32) *ICBoundingBoxesWorker {
	nHalo := len(hx)
	return &ICBoundingBoxesWorker{
		Origins: make([][3]float32, nHalo),
		Spans:   make([][3]float32, nHalo),
		Finder:  geom.NewFinder(L, [][3]float32{}),

		L: L,
		N: N,

		HX: hx,
		HR: hr,

		X: x,
	}
}

type ICBoundingBoxesWorker struct {
	Origins, Spans     [][3]float32
	IDOrigins, IDSpans [][3]int64
	Found              []bool

	L float32
	N int64

	X [][3]float32

	HX [][3]float32
	HR []float32

	Finder *geom.Finder

	xBuf  [][3]float32
	idBuf []int64
}

func (w *ICBoundingBoxesWorker) Work(fname string) error {
	f := io.OpenGadget2(fname, []string{"x", "v", "id64"})
	n := f.N[1]
	w.xBuf = GrowTo(w.xBuf, n)
	w.idBuf = GrowTo(w.idBuf, n)
	x, id := w.xBuf, w.idBuf

	f.Read("x", 1, x)
	f.Read("id64", 1, id)

	w.Finder.Reuse(x)
	for i := range w.HX {
		idx := w.Finder.Find(w.HX[i], w.HR[i])
		for j := range idx {
			idj := id[j] // Gadget IDs are offset by one.
			xj := w.X[idj-1]
			idVec := IDToVector(idj, w.N)

			if !w.Found[i] {
				w.Found[i] = true
				w.Origins[i] = xj
				w.IDOrigins[i] = idVec
			} else {
				w.Origins[i], w.Spans[i] = UpdateBBox(
					w.Origins[i], w.Spans[i], xj, w.L)
				w.IDOrigins[i], w.IDSpans[i] = UpdateBBox(
					w.IDOrigins[i], w.IDSpans[i], idVec, w.N)
			}
		}
	}

	return nil
}

func (w1 *ICBoundingBoxesWorker) Merge(w2 *ICBoundingBoxesWorker) {
	for i := range w1.Spans {
		if !w1.Found[i] {
			w1.Found[i] = w2.Found[i]

		} else if !w2.Found[i] {

		}

		w1.Origins[i], w1.Spans[i] = JoinBBoxes(
			w1.Origins[i], w1.Spans[i],
			w2.Origins[i], w2.Spans[i],
			w1.L,
		)

		w1.Origins[i], w1.Spans[i] = JoinBBoxes(
			w1.Origins[i], w1.Spans[i],
			w2.Origins[i], w2.Spans[i],
			w1.L,
		)
	}
}

func IDToVector(id, N int64) [3]int64 {
	return [3]int64{id % N, (id / N) % N, id / (N * N)}
}

func GrowTo[T any](x []T, n int) []T {
	return slices.Grow(x[:0], n)[:n]
}
