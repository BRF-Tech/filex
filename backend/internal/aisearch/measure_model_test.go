package aisearch

import (
	"context"
	"net/http"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/assistant"
)

// modelFiles are short files in Turkish and English, several of them near each
// other on purpose (two invoices, two leave papers): what a real folder holds.
var modelFiles = map[string]string{
	"fatura-mart.txt":      "Mart ayı elektrik faturası. Son ödeme tarihi 28 Mart. Ödenecek tutar 1.240 TL. Gecikme halinde faiz uygulanır.",
	"invoice-hosting.txt":  "Invoice 2026-117 for web hosting services. Amount due: 480 EUR, payable within 14 days by bank transfer.",
	"kira-sozlesmesi.txt":  "Kiracı, daireyi 1 Eylül itibarıyla iki yıl süreyle kiralamıştır. Aylık bedel her ayın beşine kadar ev sahibinin hesabına yatırılır. Depozito iki aylık tutardır.",
	"employment.txt":       "This agreement is between the company and the employee. The employee starts as a software developer, with a probation period of three months and a notice period of four weeks.",
	"izin-talebi.txt":      "12-23 Ağustos tarihleri arasında yıllık iznimi kullanmak istiyorum. Yokluğumda işlerimi Ayşe Hanım yürütecektir.",
	"sick-leave.txt":       "The doctor certifies that the patient is unable to work from 3 to 7 February because of influenza and should rest at home.",
	"tatil-plani.txt":      "Bodrum'da denize sıfır otelde yedi gece. Uçak cumartesi sabahı, dönüş pazar akşamı. Tekne turu için kişi başı ayrı ödeme var.",
	"backup-runbook.txt":   "Restore procedure: stop the database, copy last night's snapshot from the object store, start the server and check the row counts.",
	"sunucu-arizasi.txt":   "Gece 03.10'da disk doldu ve veritabanı yazmayı durdurdu. Eski günlükler silinince hizmet 03.45'te geri geldi. Uyarı eşiği yüzde seksene çekildi.",
	"mercimek-corbasi.txt": "İki bardak kırmızı mercimeği yıkayın, soğan ve havuçla kaynatın, blenderdan geçirin. Üzerine tereyağında kızdırılmış pul biber gezdirin.",
	"bread.txt":            "Mix flour, water, salt and yeast, let the dough rise overnight in the fridge and bake it in a hot iron pot for forty minutes.",
	"toplanti-notu.txt":    "Katılanlar yeni ürünün çıkışını nisana ertelemeye karar verdi. Pazarlama ekibi broşürü yenileyecek, Mehmet fiyat listesini hazırlayacak.",
	"budget.txt":           "Planned spending for next year: salaries 60 percent, rent 12 percent, marketing 15 percent, the rest is held as a reserve.",
	"arac-muayene.txt":     "Aracın fren balataları değiştirildi, egzoz ölçümü uygun bulundu. Bir sonraki muayene iki yıl sonra yapılacaktır.",
	"visa-letter.txt":      "To the consulate: we confirm that our guest will stay with us for ten days in June, and that we cover the cost of the stay.",
	"okul-karnesi.txt":     "Öğrencinin matematik notu 85, Türkçe notu 92'dir. Devamsızlığı üç gündür. Öğretmeni sınıf içi katılımını beğenmektedir.",
}

// modelQuestions: a question and the file it is about; "" for one no file is
// about. Hardly a word of a question is in its file, and some ask in the other
// language.
var modelQuestions = [][2]string{
	{"elektrik için ne kadar para vereceğim", "fatura-mart.txt"},
	{"how much do we owe for the website", "invoice-hosting.txt"},
	{"ev sahibine ne zaman para göndermem gerekiyor", "kira-sozlesmesi.txt"},
	{"how long before I can quit my job", "employment.txt"},
	{"yazın kim işe gelmeyecek", "izin-talebi.txt"},
	{"who was ill in winter", "sick-leave.txt"},
	{"deniz kenarında nerede kalıyoruz", "tatil-plani.txt"},
	{"how to get lost data back", "backup-runbook.txt"},
	{"sistem neden çöktü", "sunucu-arizasi.txt"},
	{"what can I cook with lentils", "mercimek-corbasi.txt"},
	{"evde ekmek nasıl yapılır", "bread.txt"},
	{"ürün lansmanı ne zaman", "toplanti-notu.txt"},
	{"where does the company's money go", "budget.txt"},
	{"çocuğun dersleri nasıl", "okul-karnesi.txt"},
	{"kuantum bilgisayarların hata düzeltmesi", ""},
	{"rules of ice hockey", ""},
}

// TestMeasureModel asks a real model (Ollama at FILEX_MEASURE_OLLAMA) and
// prints, for every question, the three closest files, where the right one
// stands and how close it is to the best, and how many files nearEnough and
// farOff leave - what the two thresholds are to be set by. It fails when a right
// file is not among the first three or would be left out. Skipped without the
// variable (scripts/measure-ai-search-model.sh).
func TestMeasureModel(t *testing.T) {
	base := os.Getenv("FILEX_MEASURE_OLLAMA")
	if base == "" {
		t.Skip("a measurement: FILEX_MEASURE_OLLAMA is not set")
	}
	name := os.Getenv("FILEX_MEASURE_MODEL")
	if name == "" {
		name = "bge-m3"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	e, err := assistant.NewEmbedder(assistant.KindOllama, base, "", &http.Client{Timeout: 5 * time.Minute})
	require.NoError(t, err)

	names := make([]string, 0, len(modelFiles))
	for n := range modelFiles {
		names = append(names, n)
	}
	slices.Sort(names)
	texts := make([]string, len(names))
	for i, n := range names {
		texts[i] = forDocument(name, modelFiles[n])
	}
	files, err := e.Embed(ctx, name, texts)
	require.NoError(t, err)

	type hit struct {
		name  string
		score float64
	}
	lowestRight, highestNone := 1.0, 0.0
	for _, q := range modelQuestions {
		began := time.Now()
		v, err := e.Embed(ctx, name, []string{forQuery(name, q[0])})
		require.NoError(t, err)
		took := time.Since(began).Round(time.Millisecond)
		asked := quantise(v[0])
		hits := make([]hit, len(names))
		for i := range names {
			score, ok := similarity(asked, quantise(files[i]))
			require.True(t, ok)
			hits[i] = hit{names[i], score}
		}
		slices.SortFunc(hits, func(a, b hit) int {
			switch {
			case a.score > b.score:
				return -1
			case a.score < b.score:
				return 1
			}
			return 0
		})
		best, shown := hits[0].score, 0
		for _, h := range hits {
			if h.score > farOff && h.score >= best*nearEnough {
				shown++
			}
		}
		t.Logf("%q (%s): %s %.3f, %s %.3f, %s %.3f; %d of %d shown", q[0], took,
			hits[0].name, hits[0].score, hits[1].name, hits[1].score, hits[2].name, hits[2].score, shown, len(hits))
		if q[1] == "" {
			highestNone = max(highestNone, best)
			t.Logf("    no file is about it")
			continue
		}
		at := slices.IndexFunc(hits, func(h hit) bool { return h.name == q[1] })
		right := hits[at].score
		lowestRight = min(lowestRight, right)
		t.Logf("    %s: place %d, %.3f, %.0f%% of the best", q[1], at+1, right, 100*right/best)
		if at > 2 {
			t.Errorf("%q: %s is not among the first three", q[0], q[1])
		}
		if at >= shown {
			t.Errorf("%q: the thresholds leave %s out", q[0], q[1])
		}
	}
	t.Logf("a right file is never below %.3f; a question about nothing here reaches %.3f (farOff %.2f, nearEnough %.2f)",
		lowestRight, highestNone, farOff, nearEnough)
}
