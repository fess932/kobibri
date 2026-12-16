package player

import "testing"

func TestPeaksAreLoudnessPerBucketScaledToOne(t *testing.T) {
	samples := make([]int16, 400)
	for i := 100; i < 200; i++ {
		samples[i] = 1000
	}
	for i := 300; i < 400; i++ {
		samples[i] = 4000
	}
	got := Peaks(samples, 4)
	want := []float64{0, 0.25, 0, 1}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("peaks %v, want %v", got, want)
		}
	}
	if len(Peaks(samples[:3], 10)) != 3 || Peaks(nil, 10) != nil {
		t.Error("more buckets than samples")
	}
}
