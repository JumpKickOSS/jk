package benchok

import "testing"

func TestMul(t *testing.T) {
	if Mul(2, 3) != 6 {
		t.Fatal("bad")
	}
}

func BenchmarkMul(b *testing.B) {
	b.Log("benchmark log line")
	for i := 0; i < b.N; i++ {
		Mul(i, i)
	}
}

func BenchmarkMulFail(b *testing.B) {
	b.Fatal("benchmark broke")
}

func FuzzMul(f *testing.F) {
	f.Add(2, 3)
	f.Fuzz(func(t *testing.T, a, b int) {
		if a == 2 && b == 3 && Mul(a, b) != 6 {
			t.Fatal("no")
		}
	})
}
