package main

import (
	"fmt"
	"os"
	"slices"
	"time"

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

		"L125_N1024": 1 << 30,
		"L125_N2048": 1 << 33,
	}
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintf(os.Stderr, "Must supply name of target simulation\n")
		os.Exit(1)
	}
	simName := os.Args[1]

	nTot := SimSizes[simName]
	files := GetFiles(ParticlePaths[simName])

	xf, err := ReadByID(nTot, files)
	if err != nil {
		panic(err.Error())
	}

	for i := range xf {
		if xf[i] == [3]float32{0, 0, 0} {
			panic(fmt.Sprintf("Unset index %d", i))
		}
	}
}

type errorWrapper struct {
	work   func(int, int) error
	errors []error
}

func ErrorWrapper(workers int, work func(int, int) error) *errorWrapper {
	return &errorWrapper{work, make([]error, workers)}
}

func (w *errorWrapper) Work(job, worker int) {
	// Stop early if there's an error.
	for i := range w.errors {
		if w.errors[i] != nil {
			return
		}
	}

	w.errors[worker] = w.work(job, worker)
}

func (w *errorWrapper) Error() error {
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
	workers := make([]Worker, nWorkers)
	for i := range workers {
		workers[i] = Worker{X: x}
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

type Worker struct {
	X        [][3]float32
	Names    []string
	JobTimes []float64

	xBuf  [][3]float32
	idBuf []int64
}

func (w *Worker) Load(name string) error {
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
