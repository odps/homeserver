package firma

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"
	"testing"
	"time"
)

func sum(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }

func ejemplo() *Manifest {
	return &Manifest{
		Format: Format, Tag: "v20260102.030405-abcdef0", Commit: "abcdef0" + strings.Repeat("1", 33),
		Created:    time.Date(2026, 1, 2, 3, 5, 0, 0, time.UTC),
		Artifacts:  []Artifact{{Name: "homeserver_android_arm64.tar.gz", SHA256: sum("a"), Size: 10}},
		Units:      map[string]string{"hola": sum("h")},
		Migrations: map[string][]Migration{"hola": {{File: "001_hola.sql", Class: "expand", SHA256: sum("m")}, {File: "002_otra.sql", SHA256: sum("n")}}},
		Vendor:     []Artifact{{Name: VendorName("ana/otra", "v1", "otra.tar.gz"), SHA256: sum("v")}},
	}
}

func clave(t *testing.T, name string) (PublicKey, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return PublicKey{Name: name, Key: pub}, priv
}

func codifica(t *testing.T, m *Manifest) []byte {
	t.Helper()
	b, err := m.Encode()
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestVerify(t *testing.T) {
	actual, privActual := clave(t, "actual")
	siguiente, privSiguiente := clave(t, "siguiente")
	_, privOtra := clave(t, "otra")
	keys := []PublicKey{actual, siguiente}
	b := codifica(t, ejemplo())

	for name, priv := range map[string]ed25519.PrivateKey{"actual": privActual, "siguiente": privSiguiente} {
		m, err := Verify(b, Sign(b, priv), keys)
		if err != nil {
			t.Fatalf("con la clave %s: %v", name, err)
		}
		if m.Tag != ejemplo().Tag || m.Units["hola"] != sum("h") || m.Migrations["hola"][0].Class != "expand" {
			t.Fatalf("no se lee lo que se firmó: %+v", m)
		}
	}

	sig := Sign(b, privActual)
	alterado := bytes.Replace(b, []byte(sum("h")), []byte(sum("x")), 1)
	rota := bytes.Clone(sig)
	rota[10] ^= 1
	for name, c := range map[string]struct {
		manifest, sig []byte
		keys          []PublicKey
		want          error
	}{
		"sin firma":                   {b, nil, keys, ErrUnsigned},
		"sin firma ni claves":         {b, nil, nil, ErrUnsigned},
		"manifiesto alterado":         {alterado, sig, keys, ErrBadSignature},
		"un espacio de más":           {append(bytes.Clone(b), ' '), sig, keys, ErrBadSignature},
		"firma alterada":              {b, rota, keys, ErrBadSignature},
		"firma cortada":               {b, sig[:63], keys, ErrBadSignature},
		"firma con algo detrás":       {b, append(bytes.Clone(sig), '\n'), keys, ErrBadSignature},
		"otra clave":                  {b, Sign(b, privOtra), keys, ErrBadSignature},
		"clave ya retirada":           {b, sig, []PublicKey{siguiente}, ErrBadSignature},
		"sin claves":                  {b, sig, nil, ErrBadSignature},
		"clave mal copiada":           {b, sig, []PublicKey{{Name: "actual"}}, ErrBadSignature},
		"firmado sin el contexto":     {b, ed25519.Sign(privActual, b), keys, ErrBadSignature},
		"firmado, pero no es válido":  {[]byte("{}"), Sign([]byte("{}"), privActual), keys, ErrBadManifest},
		"firmado, pero es muy grande": {make([]byte, MaxManifest+1), sig, keys, ErrBadManifest},
	} {
		if m, err := Verify(c.manifest, c.sig, c.keys); !errors.Is(err, c.want) || m != nil {
			t.Errorf("%s: %v, esperaba %v", name, err, c.want)
		}
	}
}

// El formato de la firma no puede cambiar sin querer: lo comprueban versiones ya
// instaladas, y bootstrap.sh con OpenSSL.
func TestFormatoDeLaFirma(t *testing.T) {
	priv := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{7}, 32))
	want := ed25519.Sign(priv, []byte("homeserver-release-v1\n{\"a\":1}\n"))
	if got := Sign([]byte("{\"a\":1}\n"), priv); !bytes.Equal(got, want) {
		t.Fatalf("la firma ya no es sobre «homeserver-release-v1\\n» y los bytes del fichero")
	}
}

func TestParseEstricto(t *testing.T) {
	good := string(codifica(t, ejemplo()))
	if _, err := Parse([]byte(good)); err != nil {
		t.Fatal(err)
	}
	for name, b := range map[string]string{
		"vacío":             "",
		"campo desconocido": strings.Replace(good, `"tag"`, `"extra": 1, "tag"`, 1),
		"algo detrás":       good + "{}",
		"otro formato":      strings.Replace(good, `"format": 1`, `"format": 2`, 1),
		"tag raro":          strings.Replace(good, "v20260102.030405-abcdef0", "../../fuera", 1),
		"otro commit":       strings.Replace(good, `"commit": "abcdef0`, `"commit": "abcdef1`, 1),
		"min_from raro":     strings.Replace(good, `"min_from": ""`, `"min_from": "v1"`, 1),
		"fichero con ruta":  strings.Replace(good, "homeserver_android_arm64.tar.gz", "../x", 1),
		"tamaño negativo":   strings.Replace(good, `"size": 10`, `"size": -1`, 1),
		"sha en mayúsculas": strings.Replace(good, sum("a"), strings.ToUpper(sum("a")), 1),
		"binario con ruta":  strings.Replace(good, `"hola": "`, `"a/b": "`, 1),
		"clase inventada":   strings.Replace(good, `"expand"`, `"borra"`, 1),
		"paquete sin tag":   strings.Replace(good, "ana/otra/v1/otra.tar.gz", "ana/otra.tar.gz", 1),
	} {
		if b == good {
			t.Fatalf("%s: el caso no cambia nada", name)
		}
		if _, err := Parse([]byte(b)); !errors.Is(err, ErrBadManifest) {
			t.Errorf("%s: %v", name, err)
		}
	}
	repetido := ejemplo()
	repetido.Artifacts = append(repetido.Artifacts, repetido.Artifacts[0])
	if _, err := repetido.Encode(); err == nil {
		t.Error("se admite el mismo fichero dos veces")
	}
}

func TestCheck(t *testing.T) {
	m := ejemplo()
	pkg, vendor := m.Artifacts[0].Name, m.Vendor[0].Name
	for _, c := range []struct {
		name string
		size int64
		sum  string
		ok   bool
	}{
		{pkg, 10, sum("a"), true},
		{pkg, 11, sum("a"), false},
		{pkg, 10, sum("b"), false},
		{"otro", 10, sum("a"), false},
		{vendor, 12345, sum("v"), true}, // de los de fuera no se sabe el tamaño
		{vendor, 12345, sum("w"), false},
	} {
		if err := m.Check(c.name, c.size, c.sum); (err == nil) != c.ok {
			t.Errorf("%s, %d, %.6s: %v", c.name, c.size, c.sum, err)
		}
	}
}

func TestCompareTags(t *testing.T) {
	const viejo, nuevo = "v20260102.030405-fffffff", "v20260102.030406-0000000"
	for _, c := range []struct {
		a, b string
		want int
	}{
		{nuevo, viejo, 1}, {viejo, nuevo, -1}, {viejo, viejo, 0},
		{viejo, "v20260102.030405-aaaaaaa", 0}, // el mismo segundo: ninguno es más nuevo
		{"v20261231.000000-abcdef0", "v20260101.235959-abcdef0", 1},
		// Los que no son de CI no cuentan nunca como más nuevos.
		{"v99991399.000000-abcdef0", viejo, -1}, {"v9", viejo, -1}, {"", viejo, -1}, {"w20270101.000000-abcdef0", viejo, -1},
		{"v20270101.000000-abcdef0\n", viejo, -1}, {"v20270101.000000", viejo, -1},
		{viejo, "v0-local", 1}, {viejo, "", 1}, {"zzz", "aaa", 0}, {"", "", 0},
	} {
		if got := CompareTags(c.a, c.b); got != c.want {
			t.Errorf("CompareTags(%q, %q) = %d, esperaba %d", c.a, c.b, got, c.want)
		}
	}
}

func TestParseKeys(t *testing.T) {
	a, _ := clave(t, "actual")
	b, _ := clave(t, "siguiente")
	if got := ParseKeys("", ""); len(got) != 0 {
		t.Fatalf("sin claves: %v", got)
	}
	got := ParseKeys(a.Encode(), b.Encode())
	if len(got) != 2 || !got[0].Key.Equal(a.Key) || !got[1].Key.Equal(b.Key) || got[0].Name != "actual" || got[1].Name != "siguiente" {
		t.Fatalf("%v", got)
	}
	// Con una sola también se exige firma.
	if got := ParseKeys("", b.Encode()); len(got) != 1 || got[0].Name != "siguiente" {
		t.Fatalf("%v", got)
	}
	// Una mal copiada no puede dejar la lista vacía: sería dejar de exigir firma.
	for _, bad := range []string{"x", a.Encode()[:40], a.Encode() + "=", base64.StdEncoding.EncodeToString([]byte("corta"))} {
		if got := ParseKeys(bad, ""); len(got) != 1 || got[0].Key != nil {
			t.Errorf("%q: %v", bad, got)
		}
	}
}

// Las que lleva este código tienen que estar bien copiadas.
func TestClavesDelCodigo(t *testing.T) {
	keys := PublicKeys()
	for _, k := range keys {
		if len(k.Key) != ed25519.PublicKeySize {
			t.Errorf("la clave %s de claves.go está mal copiada", k.Name)
		}
	}
	if len(keys) == 2 && keys[0].Key.Equal(keys[1].Key) {
		t.Error("las dos claves son la misma: perder una sería perder las dos")
	}
}
