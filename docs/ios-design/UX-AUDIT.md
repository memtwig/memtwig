# Memtwig per iOS: UX audit della v0.1.0 e design v0.2 (direzione v2)

stato: attivo
valido dal: 2026-12-13
Aggiornato: 2026-12-13

> Base dell'analisi: commit `df62de6` (`feat(ios): add native SwiftUI iOS 26 app for Memtwig Cloud (v0.1.0)`), tutti i file in `ios/Memtwig/` (7 view, models, store, API, asset, `Info.plist`, `project.yml`), l'identità visiva in `cloud/web/public/favicon.svg`, `cloud/web/src/index.css`, `cloud/web/src/views/EpisodesView.tsx` e `site/src/styles/global.css`.
> Mockup interattivi (Light/Dark, onboarding a 3 card, filtri, Keep/Revert): [`mockups.html`](./mockups.html). Sezioni 2-5 riscritte il 2026-12-13 sulla direzione v2 del fondatore (arioso, onboarding illustrato, multiplayer umano + agente); il §1 resta l'audit della v0.1.0.
> Lingua: questo documento è in italiano per il fondatore. **ogni stringa d'interfaccia è in English (en-US)**, come la scheda App Store Connect.

## 0. In sintesi

La v0.1.0 è un buon **client tecnico**: usa le API giuste di iOS 26 (`Tab(role: .search)`, `.tabBarMinimizeBehavior`, `ContentUnavailableView`, `@Observable`, Keychain), il codice è ordinato e non c'è nulla di "web" nel rendering. Il problema è un altro: **è un pannello di amministrazione del vault, non un'app di note**. Ogni schermata è una `List(.insetGrouped)` o un `Form` di sistema, quindi l'app sembra Impostazioni con un accento marrone. I flussi espongono il modello dati (byte, range `[a..b)`, path, score grezzi, ISO date) invece del significato.

I 5 problemi più gravi, in ordine di danno:

| # | Problema | Gravità | Dove |
|---|---|---|---|
| 1 | **Perdita di dati silenziosa nell'editor**: niente autosave; se modifichi e torni indietro con lo swipe o il back, il testo sparisce senza avviso. Il salvataggio è un bottone "Salva" che compare solo se `isDirty`. | S0 | `NoteEditorView.swift` L93-L106, nessun `onDisappear`/guard |
| 2 | **Sovrascrittura di note alla creazione**: il path nasce da uno slug ASCII (`[^a-z0-9]+` → `-`); titoli accentati o solo emoji collassano (`"Perché"` → `perch.md`, `"🎯"` → `nota.md`) e `saveNote` fa un PUT sullo stesso path, sovrascrivendo la nota esistente. Inoltre il frontmatter è scritto in italiano a mano (`stato: attivo`, `Aggiornato:`). | S0 | `NotesListView.swift` L296-L312 |
| 3 | **Il login magic link non torna nell'app**: lo schema `memtwig://` è registrato in `Info.plist` ma non esiste nessun `.onOpenURL`, nessun Universal Link, nessun passkey (anche se `AuthConfigResponse.passkeysEnabled` esiste). L'utente deve aprire Mail, copiare l'URL del bottone e incollarlo in un campo di testo. Sul primo schermo ci sono anche URL server e Bearer token. | S1 | `AuthView.swift` L53-L150, `MemtwigApp.swift` |
| 4 | **Editor a due modalità `Lettura / Modifica`** in un segmented control al posto del titolo: la modalità Modifica è un `TextEditor` monospace con markdown grezzo, la Lettura è un renderer parziale (niente liste numerate, checklist, link, wikilink, tabelle). Il titolo compare due volte (nav bar + H1). È l'opposto di Apple Notes / Bear: per scrivere servono due tap e un cambio di contesto. | S1 | `NoteEditorView.swift` L9-L12, L69-L90, L218-L370 |
| 5 | **Lingua e identità incoerenti**: UI in italiano (`CFBundleDevelopmentRegion = it`, stringhe hard-coded, nessun String Catalog) con "Curator" in inglese; scheda App Store in en-US. Il brand si riduce all'`AccentColor`: launch screen pieno color ambra/marrone, poi flash a `systemGroupedBackground` grigio freddo. Nessuna traccia della carta crema e del navy che definiscono Memtwig su web e sito. | S1 | `Info.plist` L6, L45-L48, `MemtwigApp.swift` L30 |

**Direzione v2 (2026-12-13).** Il primo giro ha fissato i flussi giusti (editor senza Read/Edit, accesso senza copia-incolla, timeline leggibile, Curator reversibile). La v2 cambia tono e baricentro: più aria e meno dettagli in vista, SF Pro Rounded al posto di New York, CTA ambra chiara con testo navy, un onboarding illustrato in tre card, e soprattutto il **multiplayer umano + agente** come contenuto principale: chi ha scritto ogni nota, ogni episodio e ogni paragrafo si vede subito, e ogni modifica di un agente si tiene o si annulla con un tap. L'editor diventa WYSIWYG puro: nessuna sintassi Markdown in vista, mai.

Scala di gravità usata nel documento: **S0** perdita o corruzione di dati · **S1** blocca o scoraggia l'uso quotidiano · **S2** attrito o confusione ricorrente · **S3** rifinitura.

## 1. Audit schermata per schermata (v0.1.0)

### 1.1 Fondamenta (vale per tutta l'app)

**Cosa funziona**
- Stack moderno e corretto: SwiftUI + `@Observable` + `@MainActor` store, Swift 6, deployment target iOS 26, credenziali nel Keychain.
- Tab bar nativa iOS 26 con `Tab(role: .search)` separato e `.tabBarMinimizeBehavior(.onScrollDown)`: la barra in Liquid Glass è già quella vera, non un'imitazione.
- Stati vuoti/errore con `ContentUnavailableView` coerenti su tutte le schermate.
- Il marchio è disegnato in vettoriale (`MemtwigMarkView`) e rispetta la geometria del `favicon.svg`.

**Cosa non funziona**
- **Lingua** (S1): tutte le stringhe sono letterali italiani dentro le view. `CFBundleDevelopmentRegion` è `it`. Non c'è `Localizable.xcstrings`, quindi tradurre significa toccare ogni file. Termini misti: "Curator", "run", "magic link", "Bearer" in un'interfaccia italiana.
- **Identità assente** (S1): l'unico token di brand è `AccentColor` (`#A86214` light / `#E8A962` dark). Sfondi, celle e testo sono quelli di sistema (grigio freddo), quindi Memtwig su iOS non somiglia a Memtwig su web (carta calda, navy, ambra). Il launch screen usa `UIColorName = AccentColor`: un rettangolo marrone pieno che poi lascia il posto a un grigio, il primo frame che l'utente vede è il peggiore.
- **Date come stringhe** (S2): `note.updated`, `run.startedAt`, `span.date` sono mostrate così come arrivano (`2026-12-05`, `2026-12-13 08:12` con `prefix(16)` e replace della `T`). Niente relativo ("2 h ago"), niente locale, niente `Date.FormatStyle`. L'ordinamento delle note confronta stringhe.
- **Nessun haptic, nessuna animazione di stato** (S2): zero `sensoryFeedback`, zero transizioni sui cambi di stato (salvataggio, run avviato, episodio aggiunto). L'app sembra "morta" al tocco.
- **Nessuna cache locale** (S2): ogni avvio rifà `listNotes`, `fetchEpisodes`, `fetchCuratorRuns`. Offline l'app è vuota. Per un'app di note è il primo motivo di disinstallazione.
- **Feedback globale morto** (S3): `AppStore.bannerMessage` esiste ma non è mai letto né scritto.
- **Account ripetuto** (S3): il bottone `person.crop.circle` è duplicato nella toolbar di tre tab su quattro (manca in Search), e affolla barre che hanno già 2-3 azioni.
- **iPad** (S2): `TARGETED_DEVICE_FAMILY = 1,2` ma tutto è `NavigationStack`: su iPad è un iPhone stirato, senza sidebar né split view.
- **Errori in rosso puro** (S3): `.foregroundStyle(.red)` ovunque, su sfondo grigio. Nessun linguaggio d'errore coerente (banner, toast, inline).

### 1.2 Avvio (`RootView`, stato `.checking`)

- Funziona: marchio + `ProgressView`, animazione `.snappy` sul cambio di stato.
- Non funziona: launch screen ambra → schermo grigio con spinner → contenuto. Tre sfondi diversi in un secondo (S2). `bootstrap()` aspetta `fetchAuthConfig()` **prima** di controllare le credenziali, quindi un utente già loggato paga sempre un round trip in più anche offline (S2).
- v0.2: launch screen color `Canvas` (crema / quasi nero), marchio centrato come asset vettoriale. Se ci sono credenziali si mostra subito la cache e si valida la sessione in background.

### 1.3 Accesso (`AuthView`)

**Cosa funziona**: un solo schermo, email con `textContentType(.emailAddress)`, invito mostrato solo se `signup_mode == invite_only`, errori inline.

**Cosa non funziona**
- **Il magic link non chiude il cerchio** (S1). Il footer dice letteralmente: "Ti invieremo un magic link via email. Poi incolla il link o il token qui sotto". Il link dell'email apre Safari (sessione web), non l'app. Manca `.onOpenURL` anche se lo schema `memtwig` è registrato. Copia e incolla di un URL lungo su iPhone è il flusso con più abbandono possibile.
- **Passkey assenti** (S1): `passkeysEnabled` arriva dal server e viene ignorato. Il web ha già `PasskeyPromptModal.tsx`.
- **Opzioni da sviluppatore in prima pagina** (S2): "Opzioni server e token" con URL server e `SecureField` per un Bearer OAuth sono nel primo schermo che vede un nuovo utente. Servono a chi fa self-hosting, cioè una minoranza.
- **Sembra Impostazioni** (S2): è un `Form` grouped con marchio dentro una section trasparente. Niente gerarchia, niente racconto di cosa fa Memtwig, il bottone primario è una riga di tabella centrata.
- **Due step senza stato intermedio** (S3): dopo l'invio si passa a "Conferma accesso" senza dire a quale indirizzo è partita la mail, senza "Open Mail", senza timer per il reinvio.

### 1.4 Note (`NotesListView`)

**Cosa funziona**: pull to refresh, swipe per eliminare, filtro locale istantaneo, lucchetto sulle note fuori dal contesto AI, apertura della nota appena creata.

**Cosa non funziona**
- **Cartelle nascoste in un menu** (S2): l'intera struttura del vault (165 note in `progetti/`, 35 in `clienti/`…) sta dietro un `Menu` "Cartelle" in alto a sinistra. Una lista piatta di 294 note ordinata per stringa di data non è navigabile.
- **Due ricerche in competizione** (S2): `.searchable("Filtra note")` nella tab Note e la tab Search ibrida. Due campi, due comportamenti, nessuna spiegazione della differenza.
- **Il vault privato è solo un'icona** (S2): "privata" è dedotto da `!inAIContext` e, per le cartelle, da `folder.hasPrefix("private")`. Non c'è un luogo "Private", non c'è un badge leggibile, non si capisce che cosa significhi essere fuori dal contesto AI.
- **Niente pinned, niente recenti raggruppati** (S2): nessun modo di tenere in cima le 3-4 note che si aprono ogni giorno.
- **Eliminazione a un tap senza undo** (S1): lo swipe trailing elimina subito via API. Nessuna conferma, nessun "Undo" (lo stesso gesto in Apple Notes sposta nel Cestino recuperabile).
- **Riga troppo densa e troppo tecnica** (S3): titolo + data grezza + excerpt + cartella + chip di stato (`attivo`) su quattro livelli tipografici diversi. Il chip di stato ripete un'informazione di frontmatter che quasi sempre vale "attivo".
- **Toolbar sovraffollata** (S3): Cartelle a sinistra, nuova nota e account a destra, più il campo di ricerca: quattro controlli prima di vedere una nota.

### 1.5 Nuova nota (`NewNoteSheet`)

- **Un modulo di tre campi per catturare un pensiero** (S1): titolo obbligatorio, cartella come testo libero (con chip), "Contenuto iniziale" in un `TextEditor` dentro una section. Catturare un'idea mentre cammini richiede 5 tap e una decisione sulla tassonomia.
- **Sovrascrittura** (S0): vedi punto 2 della sintesi. Lo slug ASCII scarta lettere accentate ed emoji. Due titoli che collassano sullo stesso slug producono lo stesso path e il secondo salvataggio cancella il primo.
- **Frontmatter hard-coded in italiano** (S1): `stato: attivo` / `Aggiornato:` scritti dall'app. È una convenzione del vault personale di Vitto, non dello standard memtwig. Per un utente en-US è rumore dentro la sua nota.
- **Cartella come testo libero** (S2): typo = cartella nuova creata in silenzio.

### 1.6 Editor (`NoteEditorView`)

**Cosa funziona**: caricamento con stato e retry, menu con copia markdown/percorso, eliminazione con conferma, renderer markdown nativo leggero e selezionabile.

**Cosa non funziona**
- **Toggle `Lettura / Modifica`** (S1): un `Picker(.segmented)` al posto del titolo. È una scelta da CMS: costringe a decidere *prima* se si vuole leggere o scrivere, sposta il contenuto quando si cambia modalità e perde la posizione di scroll.
- **Modalità Modifica = sorgente grezzo** (S1): `TextEditor` in `.monospaced`, con `#`, `**`, `- [ ]` visibili e nessun aiuto. Nessuna barra di formattazione, nessun completamento `[[`.
- **Lettura incompleta** (S2): il parser riconosce solo `#`/`##`/`###`, `>`, `-`/`*`, fence e paragrafi. Liste numerate, checklist, link, wikilink, tabelle, `---` e immagini diventano testo semplice. I wikilink `[[nota]]` non sono cliccabili, quindi la rete di note (il cuore di memtwig) su iOS non esiste.
- **Perdita di dati** (S0): niente autosave e nessun guard sul back. Anche il caso opposto è rotto: se il salvataggio fallisce il banner rosso compare in cima, magari fuori schermo.
- **Titolo duplicato e metadati rumorosi** (S2): titolo inline in nav bar e H1 nel corpo. I chip mostrano il **path completo** (`progetti/memtwig/ios-v0-2.md`) come prima informazione, poi "Privata", stato, data ISO. Sono sempre visibili e scorrono via con il contenuto.
- **Eliminazione che ignora gli errori** (S2): `store.deleteNote` scrive l'errore in `notesError` e la view fa `dismiss()` comunque.

### 1.7 Ricerca (`SearchView`)

**Cosa funziona**: tab di ricerca nativa, debounce 320 ms con cancellazione del task, warning del server mostrato, `heading_path` sfruttato, empty state `.search(text:)` di sistema.

**Cosa non funziona**
- **Score grezzo** (S2): `String(format: "%.2f")` in una capsula grigia. "0.47" non dice niente: è alto? è semantico o lessicale? Il valore di una ricerca *ibrida* è proprio spiegare perché un risultato è lì.
- **Il risultato non porta al punto** (S2): `line_start`/`line_end` arrivano dall'API ma il tap apre la nota dall'inizio. Su una nota di 8 KB si perde il match.
- **Snippet senza evidenziazione** (S2): nessun highlight dei termini. Tre righe grigie uguali per tutti.
- **Path ridondante** (S3): titolo, heading path e path completo in `caption2` ripetono la stessa informazione tre volte.
- **Stato iniziale vuoto** (S3): niente ricerche recenti, niente suggerimenti, niente filtri (cartella, vault, Private incluse/escluse).

### 1.8 Episodi (`EpisodesView`)

**Cosa funziona**: totale e conteggio `pending`, scope switcher solo se esistono più scope, swipe "Dimentica" sugli episodi foglia, zoom del blocco su richiesta.

**Cosa non funziona**
- **Il decadimento logaritmico non si vede** (S1): blocchi compressi ed episodi raw sono righe identiche della stessa lista, distinte solo da un'etichetta "N episodi". L'idea forte del prodotto (dettaglio pieno sul recente, sintesi sempre più larghe sul passato) non è leggibile a colpo d'occhio.
- **Il modello dati in faccia** (S2): `"Blocco [\(start)..\(end))"` come testo di fallback, `"Dettaglio [a..b)"`, "max 280 byte", "Scope: default". Byte e intervalli semiaperti sono dettagli d'implementazione.
- **Espandere = sheet modale** (S2): ogni blocco apre una sheet con lista. Si perde il contesto temporale e non si può confrontare un blocco con i suoi vicini. Il web (`EpisodesView.tsx`) già espande inline con caret.
- **Aggiunta lenta** (S2): `+` in toolbar → sheet → DatePicker + campo + Salva. Per un log da una riga è troppo.
- **Raggruppamento temporale assente** (S3): nessun "Today / This week / Earlier", nessuna data relativa.

### 1.9 Curator (`CuratorView`)

**Cosa funziona**: job attivo visibile, avvio bloccato se c'è un job o se l'account è read-only, revert con conferma esplicita e testo che dice cosa succede (commit di revert), cronologia con file toccati.

**Cosa non funziona**
- **Non è trasparente** (S1): l'utente vede "Completed · 7 note" e un elenco di path monospace non toccabili. Non vede *cosa* è cambiato (nessun diff), non può aprire la nota toccata, il `summary_md` è mostrato come `Text` semplice con i simboli markdown visibili.
- **Nessun aggiornamento live** (S2): avviato il run, compare "messo in coda" e poi serve un pull to refresh manuale per sapere com'è andata. Nessun polling, nessuna notifica, nessuna Live Activity.
- **Stato calmo assente** (S2): la schermata è sempre una lista di azioni + cronologia. Non risponde mai alla domanda "il mio vault sta bene?".
- **Semantica dei colori di sistema** (S3): verde/rosso/arancio di sistema su sfondo grigio. "reverted" arancio somiglia a un warning.
- **Ambiguità di copy** (S3): in italiano "Annulla" è sia Cancel sia Undo ("Annulla ultimo run" accanto a "Chiudi"): è il motivo per cui la sheet di conferma ha bisogno di un sottotitolo tecnico ("git revert").

### 1.10 Account (`ProfileSheetView`)

- Funziona: email, vault, piano, barra dello storage, copia dell'URL MCP con conferma, logout con conferma.
- Non funziona: "Copiato" non torna mai a "Copia URL MCP" (S3). L'endpoint server è sempre visibile anche a chi usa il cloud (S3). `passkeysCount` non è usato (nessuna gestione passkey) (S2). Il piano è mostrato come `free (active)` (S3). Nessuna guida per collegare l'URL MCP a Claude, Codex, Cursor (è la ragione per cui un utente apre questa sheet) (S2).

## 2. Design system v2: iOS 26, arioso, multiplayer

> [2026-12-13 · fondatore] Direzione v2: estetica più "Gen Z UI" (aria, meno dettagli, angoli morbidi, tipografia calda), onboarding illustrato, e il **multiplayer umano + agente** come cuore di Notes ed Editor. Riferimenti di tono: Amie, Family, Arc Search, Craft, Flighty. Resta nativo iOS 26 (Liquid Glass su barre e bottoni flottanti, Light e Dark curati) e resta Memtwig (navy `#1B2636`, carta `#F6F3EC`, ambra `#E8A962`). Questa sezione sostituisce il design system del primo giro; l'audit del §1 resta valido.

### 2.1 Principi

1. **Aria prima della densità.** Una riga, un'idea: titolo, una riga di anteprima, chi e quando. Path, stato, cartella, byte, score e range non stanno mai in vista per default; sono a un tap (cronologia, "…", Details).
2. **Gli agenti si vedono.** Ogni nota, episodio, risultato e modifica dice chi l'ha scritto. **Persone = cerchi, agenti = squircle** (forma da icona app). È l'unica regola visiva nuova e vale ovunque.
3. **Zero Markdown visibile.** L'editor è WYSIWYG come Apple Notes. Il Markdown esiste solo sotto il cofano (file nel vault, API, sync). Nessun `#`, `**`, `- [ ]`, `[[ ]]` o backtick appare mai, nemmeno sulla riga del cursore.
4. **Ogni modifica di un agente si tiene o si annulla.** Firma leggera, `Keep` / `Revert` a un tap, undo dopo il revert.
5. **Il vetro è per i controlli.** Tab bar, accessory, toolbar, capsula co-autori, popover, barra formattazione, Skip. Contenuto, card e righe restano opachi.
6. **Calmo, non tecnico.** Il Curator e la ricerca parlano in frasi ("All tidy", "Same meaning"), non in badge colorati e numeri.

### 2.2 Colore

Token come colorset `Any` + `Dark` nell'asset catalog, esposti come `ShapeStyle` statici. Contrasti WCAG 2.x calcolati sullo sfondo indicato.

| Token | Uso | Light | Dark | Contrasto |
|---|---|---|---|---|
| `canvas` | Sfondo app | `#F6F3EC` | `#0D1015` | — |
| `paper` | Sfondo editor e sheet | `#FBF9F5` | `#0F1318` | — |
| `surface` | Card, campi, popover opachi | `#FFFFFF` | `#171C24` | — |
| `pill` | Fondo pillole filtro, chip nota, bottoni secondari | `rgba(27,38,54,.055)` | `rgba(243,239,231,.075)` | — |
| `code` | Fondo code block e codice inline | `#F3EFE7` | `#1B212B` | — |
| `ink` | Testo primario | `#1B2636` | `#F3EFE7` | 15.2 / 14.9 su surface |
| `inkSecondary` | Anteprime, metadati | `#5A6270` | `#A3A09A` | 6.1 / 6.6 su surface |
| `inkTertiary` | Tempi relativi, testo spuntato | `#646A74` | `#93908A` | 4.9 / 6.0 su canvas |
| `cta` | **Unico** bottone pieno per schermo, switch acceso, checkbox spuntata | `#E8A962` | `#E8A962` | — |
| `ctaInk` | Testo e glifi sopra `cta` | `#1B2636` | `#1B2636` | 7.5 |
| `amberInk` | Link a note (pillola), azioni testuali, "Best match" | `#8F5212` | `#E8A962` | 5.6 / 9.3 su canvas |
| `amberSoft` | Fondo pillola link, evidenziazione match | `rgba(232,169,98,.22)` | `rgba(232,169,98,.16)` | — |
| `add` / `remove` | Solo dettagli (diff completo, Sign out) | `#386347` / `#A8342A` | `#7EB08E` / `#F39A8C` | come v1 |

Cambi rispetto al primo giro:
- **CTA ambra chiara con testo navy** (`#E8A962` + `#1B2636`, 7.5:1) al posto di `#A86214` con testo bianco (4.3:1): più fresca, più leggibile, identica nei due temi. In SwiftUI: `.buttonStyle(.glassProminent)` + `.tint(.mtCTA)` + `.foregroundStyle(.mtCTAInk)`.
- Spariscono dalla UI di default `semantic` (viola), `pending` e i badge di stato colorati: il significato passa da testo e avatar.

**Palette agenti** (identità, non stato). Ogni agente ha 4 valori: `fill` (gradiente dell'avatar), `line` (firma laterale nell'editor), `soft` (velo del blocco modificato), `ink` (testo della firma, ≥ 4.5:1 su `surface`).

| Autore | Forma | Fill (gradiente 150°) | Line L / D | Soft L / D | Ink L / D (contrasto) |
|---|---|---|---|---|---|
| You (persona) | cerchio | `#34496A → #1B2636` (dark `#4A6188 → #2A3B57`) | — | — | `ink` |
| Claude | squircle | `#E28C68 → #C25A38` | `#D97757` / `#E08A66` | 7.5% / 9% | `#A4492B` 5.9 / `#F2A88B` 8.8 |
| Hermes | squircle | `#4FAE97 → #247763` | `#3E9A85` / `#4FB39B` | 7.5% / 9% | `#2B6E5F` 6.0 / `#86D1BE` 9.7 |
| Codex | squircle | `#6C788E → #384252` | `#5E6A80` / `#8693A8` | 7.5% / 10% | `#3C4656` 9.5 / `#C4CBD7` 10.5 |
| Gemini | squircle | `#7C8FF8 → #4A5FDB` | `#6276EE` / `#7D8FF5` | 7.5% / 10% | `#3F55C9` 6.3 / `#AAB7FF` 8.9 |
| Curator | squircle + glifo bacchetta | `#ECAE66 → #C9792A` | `#E0973F` / `#E8A962` | 9% / 10% | `#8F5212` 6.2 / `#F0BF7E` 10.1 |
| Altri client MCP | squircle | grigio neutro `pill` + iniziale `ink` | `inkTertiary` | `pill` | `ink2` |

Regole:
- Il monogramma bianco sta sulla metà scura del gradiente (≥ 3.4:1 sullo stop finale); l'avatar è **sempre** accompagnato dal nome in testo, quindi il colore non è mai l'unico segnale.
- I colori agenti non si usano per stati, bottoni o sfondi pieni: solo avatar, linea di firma, velo al 7-10% e testo della firma.
- Nomi e colori dei brand terzi (Claude, Gemini, Codex) restano **monogrammi su colore nostro**, niente loghi ufficiali (stessa regola del consenso OAuth in `internal/cloud/oauth.go`, che non lascia a un `client_name` qualunque il branding di Claude/ChatGPT/Gemini).

### 2.3 Tipografia

**SF Pro Rounded** per titoli, card, pillole e bottoni (calda, tattile, nativa: `.fontDesign(.rounded)`), **SF Pro** per il testo lungo e i metadati, **SF Mono** solo per codice e URL MCP. New York esce dalla UI: era la parte "editoriale pesante".

| Ruolo | Font | Size / leading | Peso | SwiftUI |
|---|---|---|---|---|
| Titolo schermata | SF Pro Rounded | 34 / 40 | Semibold | `.largeTitle.weight(.semibold)` + `.fontDesign(.rounded)` |
| Headline onboarding e sign in | SF Pro Rounded | 31 / 36 | Semibold | `.system(size: 31, weight: .semibold, design: .rounded)` scalato con `@ScaledMetric` |
| Titolo nota (editor) | SF Pro Rounded | 30 / 36 | Semibold | `.title.weight(.semibold)`, `.rounded` |
| Heading nel corpo | SF Pro Rounded | 21 / 27 | Semibold | `.title3.weight(.semibold)`, `.rounded` |
| Corpo nota | SF Pro | 17 / 26 | Regular | `.body` + `lineSpacing(4)` |
| Titolo card / riga | SF Pro Rounded | 17.5 / 22 | Semibold | `.headline`, `.rounded` |
| Anteprima, snippet | SF Pro | 15 / 20-22 | Regular | `.subheadline` |
| Pillole, label di sezione | SF Pro Rounded | 15 | Semibold | `.subheadline.weight(.semibold)`, `.rounded` |
| Chi e quando | SF Pro | 13.5 | Regular | `.footnote` |
| Firma agente | SF Pro | 13 | Semibold | `.footnote.weight(.semibold)` |
| Codice | SF Mono | 13.5-14.5 | Regular | `.callout.monospaced()` |

Regole: **mai Bold o Heavy sui titoli** (massimo Semibold). Label di sezione in sentence case ("Today", "Recent"), mai maiuscolo spaziato. Niente eyebrow sopra i titoli. Cifre che cambiano con `monospacedDigit()`. Dynamic Type sempre (nessuna size fissa senza `@ScaledMetric`).

### 2.4 Spazi, forme, profondità

- Griglia 4 pt. Margine orizzontale **24 pt** per titoli e label. Le card stanno a **16 pt** dal bordo con 18 pt di padding: il loro testo rientra di 10 pt rispetto al titolo, e la card si legge come un oggetto a sé, senza linee.
- Spaziatura verticale: tra card 10, tra gruppi 26, tra titolo schermata e primo blocco 18-20.
- **Raggi più morbidi e concentrici**: device ~55 → sheet 38 → card 24 → popover 28 → pillole e firma capsule → blocco agente 18 → code block 14. Sempre `RoundedRectangle(cornerRadius:style: .continuous)`; dentro container glass `ConcentricRectangle()`.
- **Niente divisori**: le righe sono card separate da 10 pt (Notes, Search, Curator) o elementi su una rail (Episodes). Le sole hairline rimaste sono nella tastiera di sistema.
- Ombre solo in light e solo morbide: `0 1 1 / 2.5%` + `0 10 28 −16 / 16%` navy. In dark nessuna ombra, si separa con `surface` su `canvas`.
- Hit area minima 44×44; pillole alte 36 con area di tocco estesa a 44.

### 2.5 Liquid Glass: dove e come

| Elemento | Trattamento | API |
|---|---|---|
| Tab bar (Notes · Episodes · Curator + Search) | Vetro di sistema, minimizza in scroll | `TabView` + `Tab(role: .search)` + `.tabBarMinimizeBehavior(.onScrollDown)` |
| Accessory "New note" / "Log an episode" / mini player del Curator | Vetro sopra la tab bar | `.tabViewBottomAccessory { … }` |
| Capsula co-autori (editor) | Bottone glass in toolbar con `AvatarStack`; apre il popover | `ToolbarItem(placement: .principal)` + `.buttonStyle(.glass)` |
| Popover co-autori | Vetro più denso, si espande dalla capsula | `.popover` con `.presentationCompactAdaptation(.popover)`, morph `glassEffectID` |
| Barra formattazione | Capsula glass sopra la tastiera | `GlassEffectContainer` + `.glassEffect(.regular.interactive(), in: .capsule)` |
| Bottom bar editor in lettura | Capsula glass centrata (checklist, foto, dettatura, nuova nota) | `.toolbar { ToolbarItemGroup(placement: .bottomBar) }` |
| CTA (Continue, Passkey, Run Curator, Done) | Vetro prominente ambra, testo navy | `.buttonStyle(.glassProminent)` + `.tint(.mtCTA)` |
| Secondari (Magic link, Skip, cartelle) | Vetro neutro | `.buttonStyle(.glass)` |
| Sheet (Account, Capture) | Materiale sheet iOS 26 | `.presentationDetents([.medium, .large])` |

Mai: vetro su card, righe, firme agente o snippet; vetro su vetro; più di un `.glassProminent` per schermo.

### 2.6 Identità degli autori (componente nuovo)

`AuthorAvatar(author:size:)` e `AvatarStack(authors:max:)` sono i componenti più usati dell'app.

| Dove | Taglia | Contenuto |
|---|---|---|
| Card nota (Notes, Search) | 22 pt, stack max 2 | ultimo autore davanti (`zIndex` decrescente), poi gli altri |
| Strip "chi ha scritto oggi" | 26 pt, stack max 3 | agenti attivi oggi; bolla "typing" se uno sta scrivendo ora |
| Capsula co-autori editor | 26 pt, stack max 3 | You + agenti che hanno toccato la nota |
| Popover co-autori | 34 pt | riga per autore: nome, cosa ha fatto ("Added a paragraph"), tempo |
| Firma blocco agente | 20 pt | dentro la pillola `Claude · 2h` |
| Nodo della rail Episodes | 30 pt | chi ha loggato l'episodio |
| Sheet Account | 34 pt (agenti), 64 pt (te) | roster agenti con ultima attività |

Bordo di separazione 2 pt del colore dello sfondo su cui sta l'avatar (`surface`, `paper`, `canvas` o vetro). La bolla "typing" (tre puntini animati, Reduce Motion = statici) è l'unico segnale di presenza live: niente pallini verdi di stato.

### 2.7 Iconografia (SF Symbols 7)

Peso `.medium` in toolbar, `.regular` nelle righe, rendering `.hierarchical`.

| Concetto | Simbolo |
|---|---|
| Tab Notes / Episodes / Curator | `note.text` / `timeline.selection` / `wand.and.sparkles` |
| Nuova nota | `plus` (accessory), `square.and.pencil` (bottom bar editor) |
| Cartelle | `folder` (capsula in Notes) |
| Private | `lock.fill` dopo il titolo |
| Checklist / elenco | `checklist` / `list.bullet` |
| Link a una nota | `link` nella barra, `doc.text` dentro la pillola |
| Stili testo | label testuale `Aa` (non un simbolo) |
| Keep / Revert | `checkmark` / `arrow.uturn.backward` |
| Passkey / Magic link | `faceid` / `envelope` |
| Run Curator | `play.fill` |
| Best match | `sparkle` |

Spariscono dalla barra: `number` (tag), `[[ ]]` testuale. Gli agenti non hanno icone: hanno avatar.

### 2.8 Micro-interazioni e haptics

| Evento | Animazione | Haptic |
|---|---|---|
| Swipe tra card onboarding | Pagina con molla `.smooth(duration: 0.55)`, il glow di sfondo cambia colore in dissolvenza, il dot attivo si allunga | `.selection` |
| Passkey riuscita | Face ID di sistema, poi transizione al Notes home | `.success` |
| Filtro Notes | La lista si ricompone con `.animation(.snappy)` e `matchedGeometryEffect` sulle card che restano | `.selection` |
| Un agente scrive ora | Bolla typing sull'avatar nella strip e nella card | nessuno |
| Nuova modifica agente arriva mentre leggi | Il blocco compare con velo che sfuma da 20% a 7% in 1.2 s, niente salti di scroll sopra la viewport | nessuno |
| Tap sulla firma | Pillola si allarga e rivela `Keep` / `Revert` (`.glassEffectTransition` non serve: è una superficie opaca, `.spring(duration: 0.3)`) | `.selection` |
| Keep | Velo e linea svaniscono, il testo resta fermo | `.success` |
| Revert | Testo barrato e attenuato + "Reverted · Undo" per 5 s, poi il blocco collassa | `.warning` prima, `.success` dopo |
| Switch "Agent edits" | Tutte le firme e i veli in dissolvenza, testo immobile | `.selection` |
| Toggle checklist | Cerchio → riempimento ambra con check navy (`.symbolEffect(.bounce)`), testo barrato | `.impact(flexibility: .soft)` |
| Espandi blocco Episodes | Altezza `.snappy`, figli in cascata 30 ms | `.selection` |
| Run Curator | CTA → mini player nell'accessory | `.start`, `.success` a fine run |

Tutto rispetta `accessibilityReduceMotion` (dissolvenze al posto di spostamenti) e `accessibilityReduceTransparency` (vetro → `surface` opaco).

### 2.9 Copy e localizzazione

- Base **en-US** con String Catalog (invariato dal primo giro); italiano come localizzazione successiva.
- Glossario: **Note**, **Private**, **Agent**, **Agent edit**, **Keep**, **Revert**, **Suggestion** (proposta del Curator), **Episode**, **Summary**, **Curator**, **Magic link**, **Passkey**.
- Tempi relativi brevi nelle card (`now`, `12m`, `2h`, `Yesterday`, `Mon`, `Dec 2`); frase intera solo nel popover ("Edited 12m ago").
- Motivi di un risultato in parole: "Same meaning" (semantic), "Exact words" (keyword). Mai score, range, byte, SHA o path in vista.
- Onboarding: tre frasi di prodotto, nessuna spiegazione dei controlli.

## 3. Flussi UX ridisegnati (v2)

### 3.1 Onboarding illustrato e accesso

```mermaid
flowchart LR
    O1["Card 1: one shared brain"] --> O2["Card 2: see what agents write"] --> O3["Card 3: private stays yours"]
    O1 -.->|"Skip"| S
    O3 -->|"Get started"| S["Sign in: Passkey or magic link"]
    S -->|"Continue with Passkey"| F["Face ID"] --> H["Notes home"]
    S -->|"Email me a magic link"| M["Check your inbox: Open Mail, 6-digit code"]
    M -->|"Universal Link via onOpenURL"| P{"Passkey saved?"}
    P -->|"no"| SP["Save a passkey? one Face ID, shown once"] --> H
    P -->|"yes"| H
    S -.->|"Self-hosting? Connect a server"| SH["Sheet: server URL and token"]
```

Decisioni:
- **Tre card**, `TabView(.page)` con indicatore custom (dot attivo allungato), illustrazioni come asset vettoriali (PDF/SVG nell'asset catalog con varianti Any/Dark, o `Canvas` SwiftUI) che riprendono la regola cerchio/squircle. Copy:
  1. "Your notes and your AI agents. One shared brain." · "Claude, Hermes, Codex and Gemini read and write the same notes you do."
  2. "See what your agents write and remember." · "Every agent edit is signed. Keep it or revert it with one tap."
  3. "Private notes stay yours." · "Lock any note and it stays out of every agent's reach."
- Onboarding solo al primo avvio (`@AppStorage("didOnboard")`); Skip porta al sign in.
- **Sign in a due scelte**: Passkey come unica CTA ambra, magic link come bottone glass sotto il campo email. Il campo email ha `textContentType(.username)` così QuickType propone la passkey salvata.
- "Check your inbox" mostra l'indirizzo, Open Mail (`mailto:` o `message://`), codice a 6 cifre (`.oneTimeCode`) e "Use a different email". Universal Link e AASA come nel primo giro.

### 3.2 Notes home multiplayer

```mermaid
flowchart TD
    T["Notes (large title) + glass capsule: Folders, Account"] --> P["Presence strip: Claude and Hermes · 3 notes today"]
    P --> F["Pills: All · Mine · Agents · Private"]
    F --> G["Groups by day: Today, Yesterday, This week"]
    G --> C["Card: title, one-line preview, avatars + relative time"]
    P -->|"tap"| FA["Filter = Agents"]
    C -->|"tap"| E["Editor"]
```

Decisioni:
- **Strip di presenza** sopra i filtri, solo se almeno un agente ha scritto oggi; altrimenti non c'è (niente stato vuoto). Tap = filtro Agents. Se un agente ha scritto negli ultimi 60 s mostra la bolla typing e la card dice "Hermes is writing · now".
- **Filtri**: `All` (default), `Mine` (ultima modifica o autore tuo), `Agents` (almeno un agente tra gli autori), `Private` (note escluse dal contesto AI). Pillole custom, non `Picker(.segmented)`: più ariose e con area di tocco 44.
- **Card**: titolo (1 riga), anteprima (1 riga, testo semplice estratto dal Markdown senza simboli), `AvatarStack` + nome dell'ultimo autore + tempo relativo. Lucchetto dopo il titolo se Private. Nient'altro.
- Cartelle e Pinned spostati: capsula glass "Folders" in alto (lista cartelle in sheet), Pinned come gruppo in cima solo se esiste almeno una nota pinned.
- Swipe: `Pin` (leading), `Delete` con Undo (trailing). Context menu: Pin, Move, Make private, Share, Delete.

### 3.3 Editor unificato WYSIWYG e multiplayer

```mermaid
stateDiagram-v2
    [*] --> Reading: open note
    Reading --> Writing: tap in text
    Writing --> Reading: Done or keyboard dismissed
    Writing --> Writing: autosave 800 ms after last keystroke
    Reading --> Signature: tap agent signature
    Signature --> Reading: Keep
    Signature --> Reverted: Revert
    Reverted --> Reading: Undo within 5 s
    Reading --> Coauthors: tap avatar capsule
    Coauthors --> History: Show history
    Reading --> Quiet: Agent edits off
    Quiet --> Reading: Agent edits on
```

Decisioni:
- **Regola assoluta: zero sintassi Markdown in vista.** Heading già formattati, grassetto e corsivo veri, checkbox rotonde toccabili, elenchi con pallini veri, link a note come pillola ambra con icona (tap apre la nota, long press anteprima), code block su fondo `code` senza backtick, codice inline come piccola capsula mono. Frontmatter YAML mai nel testo (vive nella cronologia/metadati).
- **Modello**: il documento in memoria è un `AttributedString` (o `NSAttributedString` in TextKit 2) con attributi custom (`.heading(level)`, `.checklist(done)`, `.noteLink(path)`, `.codeBlock(lang)`, `.agentEdit(id)`). Conversione **Markdown → rich text** con `swift-markdown` (Apple) e **rich text → Markdown** con un serializer nostro, round trip testato su tutto il vault (vedi §4.5).
- **Inserire formattazione senza simboli**: barra glass sopra la tastiera con `Aa` (Title, Heading, Body, Monospaced, Bold, Italic), checklist, elenco, link a nota, foto, chiudi tastiera. Il link apre un picker di note (ricerca locale per titolo) e inserisce la pillola. Scorciatoie da abitudine (`[[`, `- [ ] `, `# `) sono **trasformazioni istantanee**: il testo digitato diventa subito la pillola, la checkbox o l'heading, i simboli non restano.
- **Header co-autori**: in toolbar una capsula glass con `AvatarStack` (You + agenti). Tap → popover: una riga per autore con cosa ha fatto ("Added a paragraph", "Added a code example") e quando, più "Show history" (cronologia commit del file). Il titolo della nota non sta in nav bar finché non si scrolla.
- **Firma delle modifiche agente**: ogni intervallo scritto da un agente e non ancora "kept" ha linea laterale 3 pt nel colore `line` dell'agente, velo `soft` 7-10%, raggio 18, e sotto una pillola `Claude · 2h ⌄`. Tap sulla pillola → `Keep` (pieno navy) e `Revert` (pill). Keep toglie firma e velo (stato per utente). Revert applica la patch inversa di quell'intervallo e mostra "Reverted · Undo" per 5 s.
- **Switch "Agent edits"** sotto il titolo, accanto a "Edited 12m ago": spento, tutte le firme spariscono e il testo non si sposta di un pixel (firma e velo sono decorazioni, non layout che cambia altezza: la pillola si nasconde con `opacity` + spazio riservato, oppure è overlay). Default acceso; la scelta si ricorda per nota.
- **Mentre scrivi** le firme si riducono alla sola linea laterale (niente pillole sotto il pollice). Done è l'unico controllo ambra; "Saved" con check discreto.
- Autosave, guard di uscita, conflitti: invariati dal primo giro (P0.1). In più: se un agente modifica la nota mentre è aperta, il suo blocco entra con il velo che sfuma (§2.8) e la posizione di lettura non salta.

### 3.4 Capture rapido

Invariato nella logica (accessory → sheet con tastiera aperta, prima riga = titolo, `inbox/`, slug Unicode-safe con anti-collisione). Cambia il tono: l'accessory dice "New note" con `plus` ambra, la sheet è la stessa superficie WYSIWYG dell'editor (niente campi titolo/cartella/contenuto).

### 3.5 Episodes con autori

- Tab rinominata **Episodes** (era Timeline): è la parola che usano gli utenti e gli agenti.
- **L'avatar è il nodo della rail**: a colpo d'occhio si vede se l'episodio l'hai loggato tu o quale agente. Testo dell'episodio a 16 pt, sotto "Claude · 9:12".
- Gruppi "Today", "Yesterday", "Earlier". I blocchi riassunto sono card con periodo come titolo ("Nov 20 – Dec 5"), `AvatarStack` dei contributori, prima riga "8 episodes · <summary>". Il nodo a pila cresce con la dimensione del blocco: il decadimento si vede senza barra "Resolution" e senza range.
- Tap = espansione inline via `zoomEpisode`, i figli mantengono il loro avatar. Niente sheet.
- Log a una riga dall'accessory ("Log an episode", chip "Today"), swipe Forget con Undo: invariati.
- Spariscono: barra Resolution, `#48`, `[0..16)`, badge pending (se servono, stanno nel menu "…" → Details).

### 3.6 Curator più calmo

- Hero senza box: icona squircle ambra con check, "All tidy" (28 pt rounded), "Last pass 2h ago · 7 notes", CTA "Run Curator". Se c'è un problema l'hero lo dice con la stessa forma ("1 run failed" + Retry).
- Le proposte diventano **Suggestions** nella stessa strip di presenza del Notes home ("2 suggestions waiting for you").
- "Recent": il run più recente è una sola card (avatar Curator, "This morning", "7 notes", sommario in una frase, chip delle note toccate, "See changes" · "Revert"); i run più vecchi sono righe singole. Un run revertito è una riga barrata "reverted by you, Dec 11".
- **See changes apre le note con le modifiche del Curator firmate**, cioè lo stesso pattern Keep / Revert dell'editor: un solo modello mentale per tutte le modifiche automatiche. Il diff grezzo resta in "…" → "View diff" per chi lo vuole.
- Mini player nell'accessory durante il run e polling 3 s: invariati.

### 3.7 Search

- Pillole `All · Notes · Episodes · Anyone ⌄` (l'ultima filtra per autore: You, un agente, Agents).
- Best match con etichetta ambra "Best match", titolo, heading path in `inkTertiary` ("How it fades"), snippet con termini evidenziati, riga autore (stack + nome + tempo) e a destra il motivo in parole ("Same meaning" / "Exact words"). Gli altri risultati sono card uguali senza etichetta. Gli episodi compaiono tra le note come "Episode by Hermes".
- Tap → editor aperto e scrollato a `line_start`, passaggio evidenziato 2 s. Ricerche recenti nello stato iniziale.
- Spariscono: meter a 5 segmenti, score mono, legenda colori, path mono.

### 3.8 Account e agenti

- Sheet dall'avatar del Notes home: tu (avatar 64, nome, "Free plan · 294 notes"), poi **Your agents**: roster con avatar, nome client e ultima attività ("Wrote 2h ago", "Writing now", "Not connected · Connect"). Tap su un agente → cosa ha scritto di recente, accesso (vault, scope, read-only) e "Disconnect".
- Sotto: URL MCP con Copy → Copied (2 s), poi Passkeys e Appearance, Sign out in testo rosso.

## 4. Piano di implementazione SwiftUI (v0.2, direzione v2)

### 4.1 Struttura del codice

```
ios/Memtwig/
  App/            MemtwigApp.swift, RootView.swift, MainTabView.swift, DeepLinkRouter.swift
  DesignSystem/   Tokens.swift (colori, agenti, spazi, raggi), Typography.swift (rounded helpers), Haptics.swift,
                  Components/ (AuthorAvatar, AvatarStack, TypingBubble, PresenceStrip, FilterPills,
                               NoteCard, CTAButton, ToastCenter, BrandMark)
  Features/
    Onboarding/   OnboardingView (TabView .page), OnboardingCard, Illustrations/ (3 asset Any/Dark)
    Auth/         SignInView, CheckInboxView, PasskeyService (ASAuthorization), SelfHostedSheet
    Notes/        NotesHomeView, NotesFilter, FoldersSheet, CaptureSheet, CaptureAccessory
    Editor/       NoteEditorScreen, RichTextView (TextKit 2, UIViewRepresentable),
                  MarkdownCodec (swift-markdown → AttributedString → Markdown), FormattingBar,
                  NoteLinkPicker, ChecklistAttachment, NoteLinkAttachment, CodeBlockLayout,
                  AgentEditDecorator, AgentSignatureView, CoauthorsPopover, AutosaveController
    Search/       SearchScreen, SearchResultCard, MatchReason
    Episodes/     EpisodesScreen, EpisodeRow, SummaryBlockCard, LogEpisodeBar
    Curator/      CuratorScreen, CalmHero, RunCard, SuggestionsView
    Account/      AccountSheet, AgentRoster, AgentDetailView
  Data/           MemtwigAPI.swift, KeychainStore.swift, Models.swift (+ Author, Attribution, Presence),
                  LocalCache (SwiftData)
  Resources/      Localizable.xcstrings, Assets.xcassets (colorset token + agenti, illustrazioni, BrandMark)
```

Token e autori:

```swift
import SwiftUI

extension ShapeStyle where Self == Color {
    static var mtCanvas: Color  { Color("Canvas") }    // #F6F3EC / #0D1015
    static var mtPaper: Color   { Color("Paper") }     // #FBF9F5 / #0F1318
    static var mtSurface: Color { Color("Surface") }   // #FFFFFF / #171C24
    static var mtInk: Color     { Color("Ink") }       // #1B2636 / #F3EFE7
    static var mtInk2: Color    { Color("InkSecondary") }
    static var mtCTA: Color     { Color("CTA") }       // #E8A962 both
    static var mtCTAInk: Color  { Color("CTAInk") }    // #1B2636 both
    static var mtAmberInk: Color { Color("AmberInk") } // #8F5212 / #E8A962
}

enum Author: Hashable {
    case me(initial: String)
    case agent(Agent)

    enum Agent: String { case claude, hermes, codex, gemini, curator, other }

    var isPerson: Bool { if case .me = self { true } else { false } }
    var shape: AnyShape { isPerson ? AnyShape(Circle()) : AnyShape(RoundedRectangle(cornerRadius: 0.32 * 26, style: .continuous)) }
    // fill / line / soft / ink come from colorsets "Agent/<name>/Fill|Line|Soft|Ink"
}

enum MTRadius { static let card: CGFloat = 24, popover: CGFloat = 28, agentBlock: CGFloat = 18, code: CGFloat = 14 }
enum MTSpace  { static let screen: CGFloat = 24, cardInset: CGFloat = 16, cardPadding: CGFloat = 18, cardGap: CGFloat = 10, group: CGFloat = 26 }

extension View {
    func mtDisplay(_ style: Font.TextStyle = .largeTitle) -> some View {
        font(.system(style, design: .rounded, weight: .semibold))
    }
}
```

Mappatura autore (da confermare lato backend, §4.6): `Agent(rawValue:)` sul nome normalizzato dell'harness o del client OAuth (`claude-code`, `claude` → `.claude`; `hermes`; `codex`; `gemini`; scritture del Curator → `.curator`; tutto il resto → `.other` con iniziale del `client_name`).

### 4.2 P0: bloccanti v0.2

| # | Lavoro | File | Criterio di accettazione |
|---|---|---|---|
| P0.1 | **Autosave + guard di uscita** (invariato). | `Editor/AutosaveController.swift` | Modifico, swipe back: riaprendo il testo c'è; offline resta in coda. |
| P0.2 | **Creazione sicura** (invariato): slug Unicode-safe, anti-collisione, `If-None-Match: *`, niente frontmatter imposto. | `Notes/CaptureSheet.swift`, `Data/MemtwigAPI.swift` | Nessuna nota sovrascritta da un create. |
| P0.3 | **en-US come base** (invariato). | `Info.plist`, `Localizable.xcstrings` | Nessuna stringa letterale fuori dal catalog. |
| P0.4 | **Design tokens v2**: colorset §2.2 incluse palette agenti, SF Pro Rounded via `.fontDesign(.rounded)`, raggi e spazi §2.4, launch screen `Canvas`. | `DesignSystem/*`, `Assets.xcassets` | Screenshot Light/Dark di ogni schermata confrontati con `mockups.html`. |
| P0.5 | **Editor WYSIWYG v1**: `RichTextView` TextKit 2 con `MarkdownCodec`; heading, bold/italic, elenchi, checklist toccabili (attachment view provider), pillola link nota (attachment), code block e codice inline; trasformazioni istantanee di `#`, `- [ ]`, `[[`; rimozione del segmented `Lettura/Modifica`. | `Editor/*` | **Nessun carattere di sintassi Markdown visibile** in nessuno stato (UI test che legge il testo accessibile); round trip Markdown identico byte per byte sul corpus di test; checklist si spunta al primo tap. |
| P0.6 | **Barra formattazione** con `Aa`, checklist, elenco, link nota (picker), foto, chiudi tastiera. | `Editor/FormattingBar.swift`, `NoteLinkPicker.swift` | Inserisco un link da picker → pillola; il file salvato contiene `[[Titolo]]`. |
| P0.7 | **Onboarding + Sign in**: 3 card con illustrazioni Any/Dark, Passkey come CTA, magic link con Universal Link e codice a 6 cifre, self-hosted in sheet. | `Features/Onboarding/*`, `Features/Auth/*`, AASA sul cloud | Primo avvio → 3 card → Passkey → Notes in meno di 15 s; nessun campo "incolla link". |
| P0.8 | **Delete reversibile** (invariato). | `Notes/NoteCard.swift`, `ToastCenter.swift` | Undo riporta la nota senza DELETE partito. |

### 4.3 P1: multiplayer (stessa release se il backend è pronto)

| # | Lavoro | Criterio di accettazione |
|---|---|---|
| P1.1 | **Notes home multiplayer**: `PresenceStrip`, `FilterPills` (All/Mine/Agents/Private), `NoteCard` con `AvatarStack` e tempo relativo, gruppi per giorno, Folders in sheet. Backend: autori per nota (§4.6). | Ogni card mostra l'ultimo autore corretto; il filtro Agents mostra solo note con almeno un autore agente; la strip sparisce se oggi nessun agente ha scritto. |
| P1.2 | **Firme agente nell'editor**: `AgentEditDecorator` disegna linea e velo sugli intervalli di attribuzione, `AgentSignatureView` con Keep / Revert, switch "Agent edits", firme ridotte durante la scrittura. Backend: attribuzione per intervallo e revert (§4.6). | Revert di un blocco ripristina il testo precedente di quell'intervallo e solo quello; Undo entro 5 s lo rimette; con lo switch spento nessun elemento cambia posizione. |
| P1.3 | **Popover co-autori + Show history**. | Ogni autore elencato ha un'azione e un tempo coerenti con la cronologia git del file. |
| P1.4 | **Presenza "is writing"** (bolla typing) da scritture negli ultimi 60 s. | Un agente che scrive via MCP compare in strip e card entro 5 s con app aperta. |
| P1.5 | **Episodes con autori**: avatar come nodo, card riassunto con stack contributori, espansione inline, log dall'accessory, Forget con Undo. | Un utente distingue i suoi episodi da quelli degli agenti senza leggere i nomi (test con 3 persone). |
| P1.6 | **Search v2**: pillole con filtro autore, "Same meaning / Exact words", riga autore, apertura a `line_start`. | Nessun numero di score in UI; il filtro Anyone → Claude restituisce solo risultati scritti da Claude. |
| P1.7 | **Curator calmo**: hero, Suggestions nella strip, card run unica, See changes con firme Keep/Revert, mini player. | Dopo "Run Curator" l'esito arriva senza pull to refresh; See changes apre la nota con le modifiche firmate. |
| P1.8 | **Account con roster agenti** + Copy MCP. | Ogni client OAuth collegato compare con ultima attività. |
| P1.9 | **Cache locale** (SwiftData) incluse attribuzioni, per avvio istantaneo e lettura offline. | Avvio a freddo offline mostra note, autori e firme dell'ultima sessione. |
| P1.10 | **Haptics e motion** §2.8 con Reduce Motion / Reduce Transparency. | Checklist QA §4.5 passata. |

### 4.4 P2: profondità e piattaforma

| # | Lavoro |
|---|---|
| P2.1 | iPad: `NavigationSplitView` (filtri e cartelle · lista · editor), tastiera hardware (⌘N, ⌘F, ⌘K link nota). |
| P2.2 | Share Extension e App Intents ("Capture note", "Log episode", "Ask Claude to summarize this note"), controllo Control Center. |
| P2.3 | Widget: "Today with your agents" (chi ha scritto cosa), Pinned, Curator status; Live Activity durante un run. |
| P2.4 | Notifiche opzionali per agente ("Claude edited Weekly review"), con riepilogo serale invece di push singole per default. |
| P2.5 | Revert per singolo run del Curator e decisione Suggestions da iOS. |
| P2.6 | Backlink e grafo locale ("Linked from"), anteprima pillola con `contextMenu(preview:)`. |
| P2.7 | Scansione documenti, dettatura, Writing Tools (`.writingToolsBehavior(.complete)`), con l'output dei Writing Tools firmato come "Apple Intelligence" se si sceglie di tracciarlo. |

### 4.5 Definizione di "fatto" per ogni schermata

- Screenshot Light e Dark a 393×852 e iPad 1024×1366 confrontati con `mockups.html` (stessa gerarchia, stessi spazi, stessi raggi).
- **Zero Markdown visibile**: UI test che apre 20 note reali (heading, checklist, link, code, tabelle, frontmatter) e verifica che il testo accessibile dell'editor non contenga `#`, `**`, `__`, `- [ ]`, `[[`, `]]`, `` ` ``.
- **Round trip**: test unitari `MarkdownCodec` su un corpus esportato dal vault: `markdown → rich text → markdown` identico (normalizzazione whitespace documentata), incluse note con frontmatter, tabelle e HTML inline (questi ultimi restano blocchi opachi non modificabili, mai testo grezzo).
- Contrasti §2.2 (firma agente ≥ 4.5:1 su `surface` in entrambi i temi; testo su CTA 7.5:1).
- Dynamic Type da `xSmall` a `AX3` senza troncare titoli, nomi agenti e firme; VoiceOver legge "Paragraph added by Claude, 2 hours ago. Actions: Keep, Revert".
- Reduce Motion e Reduce Transparency verificati; modalità aereo senza schermate vuote né modifiche perse.

### 4.6 Dipendenze lato backend (da pianificare insieme)

Il server registra già chi agisce: gli eventi di audit in `internal/server/server.go` hanno `Actor`, `Role` e `Harness` (header `X-Memtwig-Harness`), e il cloud conosce il `client_name` dei client OAuth (`internal/cloud/oauth.go`). Manca un'API che esponga queste informazioni per nota e per intervallo. **Da verificare** che il cloud scriva i commit del vault con un autore per client (oggi non è documentato qui).

| Bisogno iOS | Cambio richiesto | Priorità |
|---|---|---|
| Universal Link magic link + codice 6 cifre | AASA su `app.memtwig.com`, OTP accanto al token | P0 |
| Create senza sovrascrittura | `If-None-Match: *` o 409 su path esistente | P0 |
| Autori per nota (card, filtri Mine/Agents) | `GET /notes` restituisce `updated_by` (`{kind: "user"\|"agent", agent, client_name}`), `authors[]` e `updated_at` ISO | P1 |
| Firme agente per intervallo | `GET /notes/{path}/attribution` → intervalli `{line_start, line_end, author, commit, at, state}` calcolati da blame sui commit del vault con autore = client/harness | P1 |
| Keep | `POST /notes/{path}/attribution/{id}/keep` (stato per utente, non tocca il file) | P1 |
| Revert di un blocco | `POST /notes/{path}/attribution/{id}/revert` che applica la patch inversa con controllo di versione (`If-Match`), o patch calcolata dal client e PUT con `If-Match` | P1 |
| Presenza "is writing" | `GET /events` (SSE) o polling di `GET /activity?since=` con ultime scritture per agente | P1 |
| Roster agenti | `GET /agents` → client OAuth collegati con `client_name`, ultima attività, scope | P1 |
| Autore degli episodi | campo `author` su ogni episodio raw e lista contributori sui blocchi | P1 |
| Ricerca con autore e motivo | `match: ["semantic","keyword"]` e `author` per risultato, filtro `author=` | P1 |
| Diff per run Curator | `files_touched` con conteggi e attribuzioni del run | P1 |
| Pinned sincronizzato | preferenza utente lato cloud | P1 |

## 5. Decisioni aperte per Vitto

1. **Colori degli agenti**: fissi per agente (proposta: tabella §2.2, così Claude è sempre terracotta su web, iOS e Studio) o scelti dall'utente? Proposta: fissi, con `.other` neutro per i client sconosciuti.
2. **Cosa significa Keep**: solo "nascondi la firma per me" (proposta, nessuna scrittura nel vault) o anche un'approvazione registrata che gli agenti possono leggere?
3. **Default dello switch "Agent edits"**: acceso (proposta: si vede subito il valore multiplayer) o spento per chi vuole solo leggere?
4. **Notifiche agenti**: niente push per default e riepilogo serale (proposta) o push per ogni modifica?
5. **New York**: esce del tutto (proposta v2) o resta come opzione "Serif" per il corpo in Appearance?
6. **Cartella della capture** e **italiano**: proposte invariate dal primo giro (`inbox/`; italiano dopo che il glossario en-US è stabile).
