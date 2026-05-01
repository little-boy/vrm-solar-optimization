package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"strconv"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/joho/godotenv"
)

// --- STRUCTURED LOGGING ---

type logEntry struct {
	Severity string `json:"severity"`
	Message  string `json:"message"`
}

func logStructured(severity, format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	entry := logEntry{Severity: severity, Message: msg}
	if data, err := json.Marshal(entry); err == nil {
		fmt.Println(string(data))
	} else {
		log.Printf("[%s] %s", severity, msg)
	}
}

func logDebug(format string, args ...any)   { logStructured("DEBUG", format, args...) }
func logInfo(format string, args ...any)    { logStructured("INFO", format, args...) }
func logWarning(format string, args ...any) { logStructured("WARNING", format, args...) }
func logError(format string, args ...any)   { logStructured("ERROR", format, args...) }

// --- CONFIGURATION ---

const (
	VictronBatteryLifeOptimized   = 10
	VictronBatteryLifeKeepCharged = 9

	TempoColorBlue  = 1
	TempoColorWhite = 2
	TempoColorRed   = 3

	SoCMinimum             = 20
	SoCMaximum             = 85
	SoCFullChargeThreshold = 96
)

var firestoreClient *firestore.Client

// --- STRUCTURES ---

type OptimizeRequest struct {
	CurrentSoC float64 `json:"currentSoc"`
}

type OptimizerAction struct {
	BatteryLifeState *int   `json:"batteryLifeState,omitempty"`
	MinimumSoC       *int   `json:"minimumSoc,omitempty"`
	WaterHeaterOn    bool   `json:"waterHeaterOn"`
	Reason           string `json:"reason"`
	TelegramMessage  string `json:"telegramMessage,omitempty"`
}

type OpenMeteoResponse struct {
	Daily struct {
		Time                  []string  `json:"time"`
		ShortwaveRadiationSum []float64 `json:"shortwave_radiation_sum"`
	} `json:"daily"`
}

type TempoResponse struct {
	CodeJour int `json:"codeJour"`
}

type WeatherCache struct {
	Forecasts map[string]float64 `firestore:"forecasts"`
	UpdatedAt time.Time          `firestore:"updatedAt"`
}

type TempoCache struct {
	TodayColor    int       `firestore:"todayColor"`
	TomorrowColor int       `firestore:"tomorrowColor"`
	UpdatedAt     time.Time `firestore:"updatedAt"`
}

// --- UTILS ---

func getSolarThreshold() float64 {
	if val, err := strconv.ParseFloat(os.Getenv("SOLAR_THRESHOLD"), 64); err == nil {
		return val
	}
	return 15.0
}

func getHeuresCreuses() (int, int) {
	debut, _ := strconv.Atoi(os.Getenv("HEURE_CREUSE_DEBUT"))
	fin, _ := strconv.Atoi(os.Getenv("HEURE_CREUSE_FIN"))
	if debut == 0 { debut = 22 }
	if fin == 0 { fin = 6 }
	return debut, fin
}

func getCoordinates() (float64, float64) {
	lat, _ := strconv.ParseFloat(os.Getenv("LATITUDE"), 64)
	lon, _ := strconv.ParseFloat(os.Getenv("LONGITUDE"), 64)
	if lat == 0 { lat = 45.035030 }
	if lon == 0 { lon = 4.447166 }
	return lat, lon
}

func isPeakSunHour(month time.Month, hour, minute int) bool {
	timeFloat := float64(hour) + float64(minute)/60.0
	switch month {
	case time.November, time.December, time.January, time.February:
		return timeFloat >= 11.0 && timeFloat < 14.0
	case time.March, time.April, time.May:
		return timeFloat >= 11.5 && timeFloat < 16.0
	case time.June, time.July, time.August:
		return timeFloat >= 10.5 && timeFloat < 16.5
	case time.September, time.October:
		return timeFloat >= 11.0 && timeFloat < 15.5
	default:
		return false
	}
}

// --- LOGIQUE METIER ---

func main() {
	godotenv.Load()
	port := os.Getenv("PORT")
	if port == "" { port = "8080" }

	ctx := context.Background()
	client, err := firestore.NewClient(ctx, firestore.DetectProjectID)
	if err != nil {
		logError("Firestore init error: %v", err)
		os.Exit(1)
	}
	firestoreClient = client
	defer firestoreClient.Close()

	http.HandleFunc("/optimize", optimizeHandler)
	logInfo("Serveur sur port %s", port)
	if err := http.ListenAndServe(":"+port, nil); err != nil {
		logError("ListenAndServe: %v", err)
		os.Exit(1)
	}
}

func optimizeHandler(w http.ResponseWriter, r *http.Request) {
	ctx := context.Background()
	loc, _ := time.LoadLocation("Europe/Paris")
	now := time.Now().In(loc)

	var req OptimizeRequest
	if r.Body != nil {
		json.NewDecoder(r.Body).Decode(&req)
	}
	currentSoC := req.CurrentSoC
	if currentSoC == 0 { currentSoC = SoCMinimum }

	month := now.Month()
	hour := now.Hour()
	minute := now.Minute()
	HeureCreuseDebut, HeureCreuseFin := getHeuresCreuses()

	isWinter := month >= time.November || month <= time.March
	isNight := hour >= HeureCreuseDebut || hour < HeureCreuseFin
	isPeakSun := isPeakSunHour(month, hour, minute)

	logDebug("optimize: SoC=%.1f%% month=%s hour=%02d isWinter=%v isNight=%v isPeakSun=%v", currentSoC, month, hour, isWinter, isNight, isPeakSun)

	action := OptimizerAction{}
	colorMapping := map[int]string{0: "Inconnu", 1: "Bleu", 2: "Blanc", 3: "Rouge"}

	if isWinter {
		tempoData := getTempoData(ctx)
		
		// 1. Gestion du SoC Minimum (Aujourd'hui)
		minSoC := SoCMinimum
		if tempoData.TodayColor == TempoColorRed {
			minSoC = SoCMinimum // On autorise la décharge maximale en jour rouge
			action.TelegramMessage = fmt.Sprintf("Aujourd'hui: ROUGE. SoC min: %d%%.", minSoC)
		} else {
			socInt := int(currentSoC)
			if socInt > SoCMaximum { socInt = SoCMaximum }
			if socInt < SoCMinimum { socInt = SoCMinimum }
			minSoC = socInt
			action.TelegramMessage = fmt.Sprintf("Aujourd'hui: %s. SoC bloqué à %d%%.", colorMapping[tempoData.TodayColor], minSoC)
		}
		action.MinimumSoC = &minSoC

		// 2. Gestion du mode Batterie (Demain + Heures Creuses)
		blState := VictronBatteryLifeOptimized
		// Prudence : si demain est inconnu (0) ou Rouge (3)
		if tempoData.TomorrowColor == TempoColorRed || tempoData.TomorrowColor == 0 {
			if isNight {
				blState = VictronBatteryLifeKeepCharged
				action.TelegramMessage += fmt.Sprintf("\nNuit + Demain %s : Mode Maintien (Charge secteur).", colorMapping[tempoData.TomorrowColor])
			} else {
				blState = VictronBatteryLifeOptimized
				action.TelegramMessage += fmt.Sprintf("\nDemain %s : On attend 22h pour charger.", colorMapping[tempoData.TomorrowColor])
			}
		} else {
			action.TelegramMessage += fmt.Sprintf("\nDemain %s : Mode Optimisé.", colorMapping[tempoData.TomorrowColor])
		}
		action.BatteryLifeState = &blState

		// 3. Chauffe-eau
		if isNight {
			if *action.BatteryLifeState == VictronBatteryLifeKeepCharged {
				if currentSoC >= SoCFullChargeThreshold {
					action.WaterHeaterOn = true
					action.Reason = "HC - Demain Rouge : CE ON (SoC prêt)"
				} else {
					action.WaterHeaterOn = false
					action.Reason = "HC - Demain Rouge : CE OFF (Priorité charge batterie)"
				}
			} else {
				action.WaterHeaterOn = true
				action.Reason = "HC - Demain OK : CE ON"
			}
		} else {
			action.WaterHeaterOn = false
			action.Reason = "Hiver Jour : CE OFF"
		}

	} else {
		// --- LOGIQUE ÉTÉ (SOLAIRE) ---
		forecasts := getSolarForecast(ctx)
		SolarThreshold := getSolarThreshold()
		todayStr := now.Format("2006-01-02")
		tomorrowStr := now.AddDate(0, 0, 1).Format("2006-01-02")

		if isPeakSun {
			if forecasts[todayStr] >= SolarThreshold {
				action.WaterHeaterOn = true
				action.Reason = fmt.Sprintf("Pic Solaire : Fort ensoleillement (%.1f MJ/m²)", forecasts[todayStr])
			} else {
				action.WaterHeaterOn = false
				action.Reason = "Pic Solaire : Trop faible"
			}
		} else if isNight {
			if forecasts[tomorrowStr] >= SolarThreshold {
				action.WaterHeaterOn = false
				action.Reason = "Nuit : Demain sera beau, on attend"
			} else {
				action.WaterHeaterOn = true
				action.Reason = "Nuit : Demain couvert, charge secteur"
			}
		}
	}

	logDebug("optimize result: reason=%q waterHeater=%v blState=%v minSoC=%v", action.Reason, action.WaterHeaterOn, action.BatteryLifeState, action.MinimumSoC)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(action)
}

// --- DATA FETCHING ---

func getTempoData(ctx context.Context) TempoCache {
	docRef := firestoreClient.Collection("victron_cache").Doc("tempo")
	docSnap, err := docRef.Get(ctx)

	if err == nil {
		var cache TempoCache
		docSnap.DataTo(&cache)
		
		// Stratégie de cache : 6h si on sait pour demain, 15min si on attend l'info
		cacheDuration := 6 * time.Hour
		if cache.TomorrowColor == 0 { cacheDuration = 15 * time.Minute }
		
		if time.Since(cache.UpdatedAt) < cacheDuration {
			return cache
		}
	}

	newCache := TempoCache{UpdatedAt: time.Now()}
	client := http.Client{Timeout: 10 * time.Second}

	// Fetch Today
	if r, err := client.Get("https://www.api-couleur-tempo.fr/api/jourTempo/today"); err == nil {
		var t TempoResponse
		json.NewDecoder(r.Body).Decode(&t)
		newCache.TodayColor = t.CodeJour
		r.Body.Close()
	}
	// Fetch Tomorrow
	if r, err := client.Get("https://www.api-couleur-tempo.fr/api/jourTempo/tomorrow"); err == nil {
		var t TempoResponse
		json.NewDecoder(r.Body).Decode(&t)
		newCache.TomorrowColor = t.CodeJour
		r.Body.Close()
	}

	docRef.Set(ctx, newCache)
	return newCache
}

func getSolarForecast(ctx context.Context) map[string]float64 {
	docRef := firestoreClient.Collection("victron_cache").Doc("meteo")
	docSnap, err := docRef.Get(ctx)

	if err == nil {
		var cache WeatherCache
		docSnap.DataTo(&cache)
		if time.Since(cache.UpdatedAt) < 4*time.Hour {
			return cache.Forecasts
		}
	}

	lat, lon := getCoordinates()
	url := fmt.Sprintf("https://api.open-meteo.com/v1/forecast?latitude=%f&longitude=%f&daily=shortwave_radiation_sum&timezone=Europe%%2FParis", lat, lon)
	
	resp, err := http.Get(url)
	if err != nil { return map[string]float64{} }
	defer resp.Body.Close()

	var res OpenMeteoResponse
	json.NewDecoder(resp.Body).Decode(&res)

	forecasts := make(map[string]float64)
	for i, d := range res.Daily.Time {
		forecasts[d] = res.Daily.ShortwaveRadiationSum[i]
	}

	docRef.Set(ctx, WeatherCache{Forecasts: forecasts, UpdatedAt: time.Now()})
	return forecasts
}