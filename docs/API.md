# Dockpit API – Echtzeit-Systemmonitor (für das Frontend)

Alle Endpunkte liegen unter `/api/…`, erfordern eine angemeldete Session (Cookie `dockpit_session`) und sind same-origin.
GET-Anfragen brauchen kein CSRF-Token. Antwort ohne Login: `401`.

## `GET /api/system/static` – Hardware-Infos (einmalig laden)
```json
{ "cpuModel": "Intel(R) Xeon(R) ...", "threads": 8, "cores": 4, "packages": 1, "memTotalKB": 16384000,
  "topology": [ {"cpu":0,"core":0,"package":0}, {"cpu":1,"core":0,"package":0}, {"cpu":2,"core":1,"package":0} ] }
```
`topology` zeigt, welche Threads (logische CPUs) zu welchem **physischen Kern** gehören – für die Gruppierung der Kern-Anzeige (SMT/Hyper-Threading).

## `GET /api/system/stream` – Echtzeit-Messwerte (Server-Sent Events)
Ein dauerhaft offener Request (`text/event-stream`), Standard **1 Bild pro Sekunde**. Optional `?every=N`: nur jedes N-te Bild (1–60), z. B. `every=5` für eine Seite im Hintergrund.

```ts
const es = new EventSource('/api/system/stream');          // Cookie wird automatisch mitgesendet
es.onmessage = (e) => { const f = JSON.parse(e.data) as Frame; /* anzeigen */ };
es.addEventListener('session', () => { es.close(); /* Session abgelaufen -> zum Login */ });
// Bei Verbindungsabbruch verbindet EventSource automatisch neu (Server schlägt 3 s vor).
// Bei 401 (nicht angemeldet) schlägt der Aufbau fehl -> onerror: nach /api/auth/me prüfen, ggf. zum Login.
```

### Frame
```jsonc
{
  "t": 1795637934502,            // Messzeitpunkt, Unix-Millisekunden
  "dt": 1000,                    // Messintervall dieses Bildes in ms (erstes Bild nach dem Verbinden ~300 ms)
  "cpu": {
    "total": 12.3,               // Gesamtlast in %, Mittel über alle Threads (0–100)
    "user": 8.1, "system": 3.9, "iowait": 0.2, "steal": 0.0,   // Anteile an der Gesamtzeit in %
    "threads": [3.0, 45.5, -1, 0.0],   // Last je Thread (logische CPU) in %; Index = CPU-Nummer; -1 = offline
    "freqMHz": [3400, 3612, 0, 800],   // nur vorhanden, wenn cpufreq verfügbar (auf VMs meist nicht); 0 = unbekannt
    "load": [0.52, 1.25, 3.07]         // Load Average 1/5/15 min
  },
  "mem": { "totalKB": 8216208, "usedKB": 432844, "availKB": 7783364, "cachedKB": 681588,
           "swapTotalKB": 0, "swapUsedKB": 0 },                  // used = total - available (wie `free`)
  "net": {
    "rxBps": 125000, "txBps": 250000,   // Summe der PHYSISCHEN Schnittstellen in Byte/s (kein Doppelzählen von Docker-Bridges)
    "ifaces": [ { "name":"eth0", "rxBps":125000, "txBps":250000, "physical":true, "speedMbps":1000 },
                { "name":"docker0", "rxBps":0, "txBps":0, "physical":false } ]   // lo und veth* sind ausgeblendet
  },
  "power": {
    "available": true,
    "totalW": 14.2, "totalSource": "rapl-package",   // nur wenn eine sinnvolle Summe existiert; sonst Felder fehlen
    "note": "…",                                       // Erklärung, wenn nichts verfügbar ist (z. B. in VMs)
    "sources": [ { "id":"intel-rapl:0", "name":"package-0", "kind":"rapl", "watts":14.2 },
                 { "id":"intel-rapl:0:0", "name":"core", "kind":"rapl", "watts":9.8, "nested":true },
                 { "id":"hwmon3/power1_average", "name":"PPT", "kind":"hwmon", "watts":42.0 },
                 { "id":"BAT0", "name":"BAT0", "kind":"battery", "watts":16.5, "state":"discharging" } ]
  }
}
```

### Hinweise für die Darstellung
- **Raten kommen fertig berechnet** (Prozent, Byte/s, Watt) – das Frontend muss keine Differenzen bilden.
- **Energie – was die Zahl bedeutet:** `rapl-package` = Leistung des CPU-Gehäuses (Intel/AMD RAPL), **nicht** die Steckdosenleistung; `rapl-psys` (Intel „Platform“) kommt der Gesamtplattform nahe; `battery` = Entladeleistung am Laptop ≈ Gesamtverbrauch. Unterzonen (`nested: true`: core, uncore, dram) nicht zur Summe addieren. In **virtuellen Maschinen gibt es meist gar keine Sensoren** (`available:false` + `note`) – die Oberfläche sollte das als normalen Zustand zeigen. Sinnvoll ist auch eine Hochrechnung in kWh/Monat aus `totalW`.
- **Threads vs. Kerne:** `threads[i]` gehört laut `static.topology` zu Kern `core`; man kann Kerne als Mittel ihrer Threads darstellen.
- Der **erste** Frame nach dem Verbinden kommt sofort (letzter bekannter Wert, falls jünger als ~3 s), der nächste echte nach ~300 ms.
- Der Stream **verlängert die Session nicht**: Nach 30 Min. Inaktivität (bzw. 12 h Gesamtdauer) sendet der Server `event: session` und beendet ihn.
- Höchstens 32 gleichzeitige Streams (`503` darüber). Ein Browser-Tab genügt – Tabs im Hintergrund besser schließen oder `every` erhöhen.
- Frame-Größe ≈ 0,7 KB (2 Threads) bis ≈ 1,5 KB (16 Threads) → < 2 KB/s je Client.

## Veraltet
`GET /api/system/metrics` (Roh-Zähler, Polling) und `GET /api/system/info` bleiben vorerst für das bisherige Dashboard erhalten; neue Oberflächen nutzen `stream` + `static`.

## Ressourcenverbrauch (Messung)
Ubuntu 24.04-VM mit 2 vCPUs, `dockpitd` ohne Docker-Daemon: **Leerlauf 0 ms CPU/10 s, ≈ 8 MB RSS**; mit 1 bzw. 5 offenen Streams (1 Hz) **< 1 ms CPU pro Sekunde** (unter der Messauflösung von 10 ms), ≈ 9 MB RSS. Ohne Zuschauer läuft keine Messschleife. Ein Sample inkl. JSON-Kodierung kostet ≈ 5 µs bei 0 Heap-Allokationen (Benchmark mit 16 Threads auf nachgebildeten /proc-Dateien; echte Kernel-Lesezeit kommt hinzu).
