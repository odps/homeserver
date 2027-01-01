package asistente

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"homeserver/platform/app"
	"homeserver/platform/httpx"
)

// Fotos, PDF, voz y ubicación desde la página. Los ficheros se leen en memoria con límite y no
// se guardan: queda la etiqueta y el pie, como con los de Telegram.

const (
	maxFoto    = 10 << 20 // la de una cámara; al modelo va reducida (limpiaFoto)
	maxPie     = 2000     // letras de lo que se dice de un fichero
	maxCampo   = 16 << 10 // de cada campo que no es el fichero
	maxCampos  = 10
	maxSubida  = maxVoiceBytes + 1<<20 // del formulario entero; la pasarela admite algo más
	maxNombreF = 100                   // letras del nombre de un fichero
)

const (
	subeFoto = "foto"
	subePDF  = "pdf"
	subeVoz  = "voz"
)

type subida struct {
	idCliente, texto, tipo, nombre string
	hace                           float64
	datos                          []byte
}

// subidas atiende lo que se sube.
type subidas struct {
	chatWeb
	mu sync.Mutex
	// marcha son las notas que se están transcribiendo, por id_cliente: la misma otra vez
	// espera a la primera.
	marcha map[string]chan struct{}
}

func adjuntosRutas(site *httpx.Site, s *subidas) {
	site.HandleFunc("POST /chat/adjuntos", s.adjunta)
	site.HandleFunc("POST /adjuntos", s.formAdjunta)
	site.HandleFunc("POST /chat/ubicacion", s.ubica)
}

// ---- Leer lo que llega ----

func noSeLee(mensaje string) error {
	return errPedido{http.StatusUnprocessableEntity, "no_se_lee", mensaje}
}

func demasiadoGrande(tipo string) error {
	m := "Es demasiado grande."
	switch tipo {
	case subeFoto:
		m = "La foto pasa de 10 MB. Mándala más pequeña."
	case subePDF:
		m = "El PDF pasa de 5 MB. Manda solo las páginas que hagan falta."
	case subeVoz:
		m = "El audio es demasiado grande."
	}
	return errPedido{http.StatusRequestEntityTooLarge, "demasiado_grande", m}
}

func topeFichero(tipo string) int {
	switch tipo {
	case subePDF:
		return maxAttachment
	case subeVoz:
		return maxVoiceBytes
	}
	return maxFoto
}

// leeSubida lee el formulario. Lo que sobre también se lee antes de contestar: si no, a la
// pasarela se le corta el envío y no llega a ver la respuesta.
func leeSubida(rw http.ResponseWriter, r *http.Request) (in subida, err error) {
	r.Body = http.MaxBytesReader(rw, r.Body, maxSubida)
	defer func() {
		io.Copy(io.Discard, r.Body)
		var grande *http.MaxBytesError
		var mal errPedido
		switch {
		case err == nil, errors.As(err, &mal):
		case errors.As(err, &grande):
			err = demasiadoGrande(in.tipo)
		default:
			err = errPedido{http.StatusBadRequest, codInterno, "No ha llegado entero. Vuelve a mandarlo."}
		}
	}()
	mr, err := r.MultipartReader()
	if err != nil {
		return in, err
	}
	for n := 0; ; n++ {
		part, err := mr.NextPart()
		if err == io.EOF {
			return in, nil
		}
		if err != nil {
			return in, err
		}
		if n >= maxCampos {
			return in, errPedido{http.StatusBadRequest, codInterno, "No se ha entendido la petición."}
		}
		campo, tope := part.FormName(), maxCampo
		if campo == "fichero" {
			tope = topeFichero(in.tipo)
		}
		// El sitio, de una vez: creciendo a trozos una foto de 10 MB pide 40.
		var b bytes.Buffer
		if campo == "fichero" && r.ContentLength > 0 {
			b.Grow(int(min(r.ContentLength, int64(tope))) + bytes.MinRead)
		}
		if _, err := b.ReadFrom(io.LimitReader(part, int64(tope)+1)); err != nil {
			return in, err
		}
		if b.Len() > tope {
			if campo == "fichero" {
				return in, demasiadoGrande(in.tipo)
			}
			return in, pieLargo
		}
		if campo == "fichero" {
			in.datos, in.nombre = b.Bytes(), part.FileName()
			continue
		}
		v := strings.TrimSpace(strings.ReplaceAll(strings.ToValidUTF8(b.String(), ""), "\r\n", "\n"))
		switch campo {
		case "id_cliente":
			in.idCliente = v
		case "hace":
			in.hace, _ = strconv.ParseFloat(v, 64)
		case "texto":
			in.texto = v
		case "tipo":
			in.tipo = v
		}
	}
}

var pieLargo = errPedido{http.StatusRequestEntityTooLarge, "demasiado_largo", "Es demasiado largo: con un fichero caben 2.000 letras."}

// ---- Atenderlo ----

// sube atiende lo que ha llegado. texto es lo que se ha entendido de una nota de voz.
func (s *subidas) sube(ctx context.Context, c config, in subida) (r recibo, texto string, err error) {
	esPDF := bytes.HasPrefix(in.datos, []byte("%PDF-"))
	if in.tipo == "" { // el formulario sin JavaScript no lo dice
		if in.tipo = subeFoto; esPDF {
			in.tipo = subePDF
		}
	}
	switch {
	case !idVale(in.idCliente):
		return r, "", noSeEntiende
	case utf8.RuneCountInString(in.texto) > maxPie:
		return r, "", pieLargo
	case len(in.datos) == 0:
		return r, "", noSeLee("No ha llegado ningún fichero. Elige una foto o un PDF.")
	case len(in.datos) > topeFichero(in.tipo): // el formulario dice el tipo después, o no lo dice
		return r, "", demasiadoGrande(in.tipo)
	}
	e := entrada{Texto: orText(in.texto, miraEsto), Dicho: s.a.ahora(), Via: viaWeb, IDCliente: in.idCliente}
	if in.hace > 0 && in.hace <= 48*3600 {
		e.Dicho = e.Dicho.Add(-time.Duration(in.hace * float64(time.Second)))
	}
	switch in.tipo {
	case subeVoz:
		return s.voz(ctx, c, e, in.datos)
	case subePDF:
		if !esPDF {
			return r, "", noSeLee("Eso no es un PDF, o está dañado.")
		}
		nombre := fileName(&tgFileRef{FileName: cutClean(strings.ToValidUTF8(in.nombre, ""), maxNombreF)})
		e.Etiqueta, e.Partes = "[PDF: "+orText(nombre, "documento.pdf")+"]", []map[string]any{pdfPart(in.datos)}
	case subeFoto:
		foto, err := limpiaFoto(ctx, in.datos)
		switch {
		case app.IsBad(err):
			return r, "", noSeLee(err.Error())
		case err != nil:
			return r, "", err
		}
		e.Etiqueta, e.Partes = "[foto]", []map[string]any{imagePart("image/jpeg", foto)}
	default:
		return r, "", errPedido{http.StatusBadRequest, codInterno, "No se ha entendido la petición."}
	}
	r, err = s.a.recibe(ctx, c, e, deWeb{})
	return r, "", errDeCola(err)
}

// errDeCola le pone el código que entiende la página a lo que dice recibe.
func errDeCola(err error) error {
	switch {
	case errors.Is(err, errColaLlena):
		return errPedido{http.StatusConflict, "cola_llena", "Ya hay varios mensajes esperando. Espera a que conteste."}
	case errors.Is(err, errOtroMensaje):
		return errPedido{http.StatusConflict, "repetido", "Ese mensaje ya se había mandado con otro texto."}
	}
	return err
}

var errVozEspera = errPedido{http.StatusConflict, "voz_ocupada", "Estoy transcribiendo otra nota. Prueba en un momento."}

// voz transcribe una nota y la recibe como un texto. Si se cierra la página, se deja.
func (s *subidas) voz(ctx context.Context, c config, e entrada, audio []byte) (r recibo, texto string, err error) {
	if f := formatoAudio(audio); f == "" || f == "mp3" { // ningún navegador graba en MP3
		return r, "", noSeLee("No puedo leer ese audio: está dañado o es de otro tipo.")
	}
	fin := make(chan struct{})
	for {
		s.mu.Lock()
		otra := s.marcha[e.IDCliente]
		if otra == nil {
			s.marcha[e.IDCliente] = fin
		}
		s.mu.Unlock()
		if otra == nil {
			break
		}
		select {
		case <-otra: // si aquella no ha salido, la hace esta
		case <-ctx.Done():
			return r, "", ctx.Err()
		}
	}
	defer func() {
		s.mu.Lock()
		delete(s.marcha, e.IDCliente)
		s.mu.Unlock()
		close(fin)
	}()
	if r, texto, err = s.a.yaDicho(ctx, c, e.IDCliente); r.Repetido || err != nil {
		return r, texto, err
	}
	if !s.a.voice.ready() {
		return r, "", errPedido{http.StatusServiceUnavailable, "sin_voz", "No puedo escuchar notas de voz: falta instalar whisper en el móvil."}
	}
	if s.a.piezas().cola.esperando(conversacion(c)) >= maxEspera { // antes de tardar un minuto
		return r, "", errDeCola(errColaLlena)
	}
	if texto, err = s.transcribe(ctx, audio); err != nil {
		return r, "", err
	}
	e.Texto, e.Voz = texto, true
	r, err = s.a.recibe(ctx, c, e, deWeb{})
	return r, texto, errDeCola(err)
}

func (s *subidas) transcribe(ctx context.Context, audio []byte) (string, error) {
	suelta, err := cogeVoz()
	if err != nil {
		return "", errVozEspera
	}
	defer suelta()
	// Al parar el programa no se espera a que acabe: la página lo vuelve a mandar.
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	defer context.AfterFunc(s.a.piezas().directo.hastaParar(ctx), func() { cancel(errParando) })()
	texto, err := s.a.voice.transcribeYa(ctx, audio)
	var own said
	switch {
	case context.Cause(ctx) == errParando:
		return "", errPedido{http.StatusServiceUnavailable, codInterno, "Me estoy reiniciando. Vuelve a mandarla en un momento."}
	case errors.As(err, &own):
		return "", noSeLee(mayuscula(own.Error()) + ".")
	}
	return texto, err
}

func mayuscula(s string) string {
	_, n := utf8.DecodeRuneInString(s)
	return strings.ToUpper(s[:n]) + s[n:]
}

// yaDicho busca una nota que ya se transcribió: hacerlo otra vez daría quizá otro texto.
func (a *agent) yaDicho(ctx context.Context, c config, id string) (r recibo, texto string, err error) {
	var sealed []byte
	err = a.store.db.QueryRow(ctx, `SELECT t.id, m.sealed FROM turns t LEFT JOIN messages m ON m.turn_id = t.id AND m.role = 'user'
		WHERE t.chat_id = $1 AND t.client_id = $2 AND t.owner = $3 ORDER BY m.id LIMIT 1`,
		conversacion(c), id, c.AppsUser).Scan(&r.Turno, &sealed)
	if errors.Is(err, pgx.ErrNoRows) {
		return recibo{}, "", nil
	}
	if err != nil {
		return recibo{}, "", err
	}
	if sealed == nil { // se borró la conversación después
		return recibo{Turno: r.Turno, Repetido: true, Borrado: true, Fin: yaEsta}, "", nil
	}
	guardado, err := a.store.box.OpenString(sealTurn, sealed)
	if err != nil {
		return recibo{}, "", err
	}
	_, texto = separaEtiqueta(guardado)
	r.Repetido, r.Fin = true, a.piezas().cola.fin(r.Turno)
	return r, newPseudonyms(a.store, conversacion(c), false).reveal(ctx, texto), nil
}

// ---- Las rutas ----

// recibeSubida lee lo que manda la página o la app, que sí dicen de qué tipo es, y lo atiende.
func (s *subidas) recibeSubida(rw http.ResponseWriter, r *http.Request, c config) (in subida, rec recibo, texto string, err error) {
	if in, err = leeSubida(rw, r); err != nil {
		return in, rec, "", err
	}
	if in.tipo == "" {
		return in, rec, "", noSeEntiende
	}
	rec, texto, err = s.sube(r.Context(), c, in)
	return in, rec, texto, err
}

// adjunta es POST /chat/adjuntos.
func (s *subidas) adjunta(rw http.ResponseWriter, r *http.Request) {
	c, ok := s.a.persona(rw, r)
	if !ok {
		return
	}
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "multipart/form-data" || !propia(r) {
		fallaJSON(rw, http.StatusForbidden, "sin_permiso", "Esto solo se puede pedir desde la página del chat.")
		return
	}
	in, rec, texto, err := s.recibeSubida(rw, r, c)
	switch {
	case r.Context().Err() != nil: // se ha ido: no hay a quién contestar
		return
	case err == error(errVozEspera):
		daJSON(rw, errVozEspera.status, map[string]any{"error": map[string]any{
			"codigo": errVozEspera.codigo, "mensaje": errVozEspera.mensaje, "repetir": true}})
		return
	case err != nil:
		s.contestaErr(rw, err)
		return
	}
	out := map[string]any{"turno": rec.Turno, "seq": 0}
	if rec.Borrado {
		out["borrado"] = true
	}
	if in.tipo == subeVoz {
		out["texto"] = texto
	}
	status := http.StatusAccepted
	if rec.Repetido {
		status = http.StatusOK
	}
	daJSON(rw, status, out)
}

// formAdjunta es POST /adjuntos, el formulario sin JavaScript: una foto o un PDF.
func (s *subidas) formAdjunta(rw http.ResponseWriter, r *http.Request) {
	c, ok := s.a.persona(rw, r)
	if !ok {
		return
	}
	if r.Header.Get("Sec-Fetch-Site") != "" && !propia(r) {
		noPuede(rw, http.StatusForbidden, "Esto solo se puede pedir desde la página del chat.")
		return
	}
	in, err := leeSubida(rw, r)
	in.tipo = "" // se mira qué es
	var rec recibo
	if err == nil {
		rec, _, err = s.sube(r.Context(), c, in)
	}
	var mal errPedido
	switch {
	case errors.As(err, &mal):
		if mal.codigo == "repetido" {
			in.texto = ""
		}
		s.pinta(rw, r, c, app.Bad(mal.mensaje), in.texto)
		return
	case err != nil:
		s.site.Fail(rw, r, "subir un fichero", err)
		return
	}
	select {
	case <-rec.Fin:
	case <-time.After(esperaForma):
	case <-r.Context().Done():
	case <-s.a.piezas().directo.parando:
	}
	httpx.Back(rw, r, "/#fin", "")
}

// ubica es POST /chat/ubicacion: dónde está la persona, cuando pulsa el botón.
func (w chatWeb) ubica(rw http.ResponseWriter, r *http.Request) {
	var in sitio
	c, ok := w.a.pideJSON(rw, r, &in)
	if !ok {
		return
	}
	texto, seq, err := w.a.recibeUbicacion(r.Context(), c, "", in)
	if err != nil {
		w.contestaErr(rw, err)
		return
	}
	daJSON(rw, http.StatusOK, map[string]any{"texto": texto, "seq": seq})
}

type sitio struct {
	Lat *float64 `json:"lat"`
	Lon *float64 `json:"lon"`
}

// recibeUbicacion la guarda y lo cuenta en el hilo. Con id, repetirla no la cuenta dos veces.
func (a *agent) recibeUbicacion(ctx context.Context, c config, id string, in sitio) (texto string, seq int64, err error) {
	if in.Lat == nil || in.Lon == nil || math.Abs(*in.Lat) > 90 || math.Abs(*in.Lon) > 180 {
		return "", 0, noSeEntiende
	}
	chat, q := conversacion(c), &a.piezas().cola
	yaEstaba := func() (o ordenAtendida, ok bool) { // con q.entra
		if id != "" {
			o, ok = q.ordenDe(id)
		}
		return o, ok
	}
	q.entra.Lock()
	o, ok := yaEstaba()
	q.entra.Unlock()
	if ok {
		return o.texto, o.seq, nil
	}
	now := time.Now()
	l := location{Lat: *in.Lat, Lon: *in.Lon, At: now, Until: now.Add(locationTTL)}
	a.ponZona(ctx, &l) // sin q.entra: tarda, y pararía los mensajes
	q.entra.Lock()
	defer q.entra.Unlock()
	if o, ok := yaEstaba(); ok {
		return o.texto, o.seq, nil
	}
	if err := a.store.saveLocation(ctx, chat, l); err != nil {
		return "", 0, err
	}
	texto = l.guardada()
	// En el hilo queda como /ubicacion, que se mira al enseñarla: la zona no se guarda aparte, y
	// las demás ventanas también saben que la tengo y cómo borrarla.
	err = pgx.BeginFunc(ctx, a.store.db, func(tx pgx.Tx) (err error) {
		if err := a.store.ponDueno(ctx, tx, chat, c.AppsUser); err != nil {
			return err
		}
		seq, err = a.store.publica(ctx, tx, chat, c.AppsUser, 0, evOrden, evOrdenDada{Pide: "/ubicacion"})
		return err
	})
	if err != nil { // guardada está
		a.log.Warn("contar la ubicación", "err", app.Cause(err))
		return texto, 0, nil
	}
	if id != "" {
		q.apuntaOrden(ordenAtendida{id: id, seq: seq, texto: texto})
	}
	a.avisaPaginas(chat)
	return texto, seq, nil
}
