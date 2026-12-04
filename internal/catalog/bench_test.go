package catalog

import "testing"

const benchDescriptionSample = `Descripción completa de prueba.
00:00 Introducción del proyecto
02:14 Configuración inicial en Linux y Ghostty
14:35 Arquitectura hexagonal con Bubble Tea
01:02:10 Benchmarks, fuzzing y cierre de sesión
Notas adicionales al final del video.`

func BenchmarkParseTimestamps(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = ParseTimestamps(benchDescriptionSample)
	}
}

func BenchmarkEncodeSearchParams(b *testing.B) {
	f := SearchFilter{
		Sort:       "views",
		UploadDate: "week",
		Duration:   "medium",
		Type:       "video",
	}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = EncodeSearchParams(f)
	}
}
