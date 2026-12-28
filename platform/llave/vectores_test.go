package llave

import (
	"crypto/sha256"
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// Los ejemplos de la norma (https://www.w3.org/TR/webauthn-3/#sctn-test-vectors): los ha
// hecho otro, así que si aquí se entendiera algo al revés, y llavetest igual, se vería.
func TestEjemplosDeLaNorma(t *testing.T) {
	s := Sitio{RP: "example.org", Origen: "https://example.org"}
	for _, v := range []struct {
		seccion                                           string
		alg                                               int
		id, clienteAlta, datosAlta, cliente, datos, firma string
		reto, retoAlta                                    string
	}{
		{
			seccion: "16.7", alg: ES256,
			id: "yab1s0YtAoc_6gxWhiI0-Z8IFygITlEbt3YCAaiQVKU",
			clienteAlta: "eyJ0eXBlIjoid2ViYXV0aG4uY3JlYXRlIiwiY2hhbGxlbmdlIjoid1JoS1g5MzRCRjRUM0VmMVMySDFwbGEyWnJXUUdQRnRo" +
				"dzZTVnVtVklCSSIsIm9yaWdpbiI6Imh0dHBzOi8vZXhhbXBsZS5vcmciLCJjcm9zc09yaWdpbiI6ZmFsc2UsImV4dHJhRGF0" +
				"YSI6ImNsaWVudERhdGFKU09OIG1heSBiZSBleHRlbmRlZCB3aXRoIGFkZGl0aW9uYWwgZmllbGRzIGluIHRoZSBmdXR1cmUs" +
				"IHN1Y2ggYXMgdGhpczogOWE4Yk5ZaktDZ1dyQlhVLWZDbDFhZyJ9",
			datosAlta: "v6vDdDKViwYzYNOtZGHJxHNa5_jt1GWSpeDwFFKy5LVNAAAAAIdspPUgccPpslUJ7yzfftYAIMmm9bNGLQKHP-oMVoYiNPmf" +
				"CBcoCE5RG7d2AgGokFSlpQECAyYgASFYIBzyfyXaWRIIpCOcLjJPEE9YVSVHmint7t2DD0jneurlIlggWeS32mwBBuIGzjkM" +
				"k6uYoVpew4h-V_DMK-zoA7kgxCM",
			cliente: "eyJ0eXBlIjoid2ViYXV0aG4uZ2V0IiwiY2hhbGxlbmdlIjoic1JCdnBHcFh2dkY0RlJIQVZYM0ltS0EwRTlYdzhYMGtSakRC" +
				"bE1maHJiVSIsIm9yaWdpbiI6Imh0dHBzOi8vZXhhbXBsZS5vcmciLCJjcm9zc09yaWdpbiI6ZmFsc2UsImV4dHJhRGF0YSI6" +
				"ImNsaWVudERhdGFKU09OIG1heSBiZSBleHRlbmRlZCB3aXRoIGFkZGl0aW9uYWwgZmllbGRzIGluIHRoZSBmdXR1cmUsIHN1" +
				"Y2ggYXMgdGhpczogQVpNd3lNeEliRDgtdWd1Rk5wNnI4USJ9",
			datos: "v6vDdDKViwYzYNOtZGHJxHNa5_jt1GWSpeDwFFKy5LUNAAAAAA",
			firma: "MEUCIGlJadPuko3m8C7yOpxkTX13mRZFFzSpS0MlQvSYoevpAiEAiwgZyCQhipcVLNCZxVv7FHeynZAKSaZAGDFPm_zNoWM",
			reto:  "sRBvpGpXvvF4FRHAVX3ImKA0E9Xw8X0kRjDBlMfhrbU", retoAlta: "wRhKX934BF4T3Ef1S2H1pla2ZrWQGPFthw6SVumVIBI",
		},
		{
			seccion: "16.10", alg: RS256,
			id: "mSoYrMg_Z1M2AMETiktMS9I23hNinPAl7RfLALALdN8",
			clienteAlta: "eyJ0eXBlIjoid2ViYXV0aG4uY3JlYXRlIiwiY2hhbGxlbmdlIjoidnFqd2R3QUp2VmZ5d045djZwOTBPaWZrdGh1LWtqeUdM" +
				"SHF0ZXBfSTVLWSIsIm9yaWdpbiI6Imh0dHBzOi8vZXhhbXBsZS5vcmciLCJjcm9zc09yaWdpbiI6ZmFsc2V9",
			datosAlta: "v6vDdDKViwYzYNOtZGHJxHNa5_jt1GWSpeDwFFKy5LVdAAAAAEKPiHgpi5hio2rYx1J7_vIAIJkqGKzIP2dTNgDBE4pLTEvS" +
				"Nt4TYpzwJe0XywCwC3TfpAEDAzkBACBZAbQD____________________________________________________________" +
				"________________________________________________________________________________________________" +
				"________________________________________________________9_______________________________________" +
				"________________________________________________________________________________________________" +
				"__________________-AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA" +
				"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA" +
				"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAABIUMBAAE",
			cliente: "eyJ0eXBlIjoid2ViYXV0aG4uZ2V0IiwiY2hhbGxlbmdlIjoiS1Y5WjlmcVA1aXhheXA0bllteDR5Tm8zYXViWXpTM1NtdXV0" +
				"WUI0YnhNVSIsIm9yaWdpbiI6Imh0dHBzOi8vZXhhbXBsZS5vcmciLCJjcm9zc09yaWdpbiI6ZmFsc2V9",
			datos: "v6vDdDKViwYzYNOtZGHJxHNa5_jt1GWSpeDwFFKy5LUZAAAAAA",
			firma: "AQY9UtfDm01DL8cGPF2T5YK9yxaInNcfiI1n2IDqcwpChJjTvI4e4R8rHsvmwpKxGMVf-q3e-oytClTdE3xR8e7Gc_G7bE0X" +
				"idaCaiIrItD1hfyQH9yTMhLledGZuJ1nKqRIkTM-ahNVU2Al6CslWQJWw1OCKbVXNwg7L2uTd-SeJHLxGVL3n90NoYC1_9kB" +
				"tASajwgbtAcRvvdsYq7ZQ1cfLQV1MEy1SdaNiJL5UIajD5Nxau6Bj43AbpbA1eDtTPqf2Hc9kEZLaM8UD3mGZm_5yeMwKs0F" +
				"NdYNdp9GXiq1fviqvIn8z-97oypkFUqLPSa-Ipj0cLjMU3fb49_UsLRfjwHmO95s_Ha2J3H5twqifPQBUsrZOqWs14T9S5D2" +
				"duLqgo0L8kAK67quQVPlg49Tf4i2IoNGeCqTqJm-Zux33kWz788xHaYyHJLmsM0Rv-ZTvz6YzujjQfAtZ9u2-cmNnoF4CQz7" +
				"W3D7xtVBWZrHlK4vHU3hKG7I3owtr3sdFchDjpDZJN9cGQRSIKTIQ4wbl5u-AWzz0O7sI8OZnUiCzGRbd23pMHVmEs3G3TmB" +
				"YP8Cpg",
			reto: "KV9Z9fqP5ixayp4nYmx4yNo3aubYzS3SmuutYB4bxMU", retoAlta: "vqjwdwAJvVfywN9v6p90Oifkthu-kjyGLHqtep_I5KY",
		},
	} {
		t.Run(v.seccion, func(t *testing.T) {
			a, err := LeeAlta(respuesta(map[string]string{"id": v.id, "clientDataJSON": v.clienteAlta, "authenticatorData": v.datosAlta}), s)
			if err != nil {
				t.Fatal(err)
			}
			if a.Alg != v.alg || a.Reto != v.retoAlta || a.AAGUID == "" {
				t.Fatalf("%+v", a)
			}
			f, err := LeeFirma(respuesta(map[string]string{"id": v.id, "clientDataJSON": v.cliente, "authenticatorData": v.datos, "signature": v.firma}), s)
			if v.alg == RS256 {
				// El de RSA no pide la huella ni el PIN: aquí no vale. Se mira solo la firma.
				if err == nil || !strings.Contains(err.Error(), "no ha pedido la huella") {
					t.Fatal(err)
				}
				f = firmaSinUV(t, v.id, v.cliente, v.datos, v.firma, s.RP)
			} else if err != nil {
				t.Fatal(err)
			} else if f.Reto != v.reto {
				t.Fatal(f.Reto)
			}
			if _, err := f.Comprueba(a.Llave); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func respuesta(m map[string]string) []byte {
	b, err := json.Marshal(m)
	if err != nil {
		panic(err)
	}
	return b
}

func firmaSinUV(t *testing.T, id, cliente, datos, firma, rp string) Firma {
	t.Helper()
	lee := func(s string) []byte {
		b, ok := leeB64(s, maxDatos)
		if !ok {
			t.Fatal("no se lee")
		}
		return b
	}
	d, c := lee(datos), sha256.Sum256(lee(cliente))
	return Firma{ID: lee(id), rp: rp, sincroniza: d[32]&marcaBE != 0, firmado: slices.Concat(d, c[:]), firma: lee(firma)}
}
