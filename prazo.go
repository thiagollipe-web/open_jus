package main

import (
	"encoding/json"
	"io"
	"net/http"
	"time"
)

// Mesmo calendário do serviço original. Datas em UTC, sem conversão de fuso.
func pascoa(y int) time.Time {
	a, b, c := y%19, y/100, y%100
	h := (19*a + b - b/4 - (b-(b+8)/25+1)/3 + 15) % 30
	l := (32 + 2*(b%4) + 2*(c/4) - h - c%4) % 7
	d := h + l - 7*((a+11*h+22*l)/451) + 114
	return time.Date(y, time.Month(d/31), d%31+1, 0, 0, 0, 0, time.UTC)
}
func util(d time.Time, extra map[time.Time]bool) bool {
	md := int(d.Month())*100 + d.Day()
	if d.Weekday() == time.Sunday || d.Weekday() == time.Saturday || md >= 1220 || md <= 120 || extra[d] {
		return false
	}
	switch md {
	case 421, 501, 907, 1012, 1102, 1115, 1120:
		return false
	}
	switch d.Sub(pascoa(d.Year())) / (24 * time.Hour) {
	case -48, -47, -2, 60:
		return false
	}
	return true
}
func prazo(w http.ResponseWriter, r *http.Request) {
	code, v := calculate(r.Body)
	reply(w, code, v)
}
func calculate(body io.Reader) (int, obj) {
	p := struct {
		Inicio string
		Dias   int
		Uteis  bool     `json:"dias_uteis"`
		Extras []string `json:"feriados_extras"`
	}{Uteis: true}
	invalid := obj{"detail": "Use datas AAAA-MM-DD e 1 a 365 dias."}
	dec := json.NewDecoder(body)
	if dec.Decode(&p) != nil || dec.Decode(new(any)) != io.EOF || p.Dias < 1 || p.Dias > 365 || len(p.Extras) > 1000 {
		return 422, invalid
	}
	d, err := time.Parse(time.DateOnly, p.Inicio)
	if err != nil || d.Year() < 1 {
		return 422, invalid
	}
	extra := map[time.Time]bool{}
	for _, v := range p.Extras {
		t, e := time.Parse(time.DateOnly, v)
		if e != nil {
			return 422, invalid
		}
		extra[t] = true
	}
	first := ""
	fund := []string{"CPC art. 224, caput: exclui-se o dia do começo e inclui-se o do vencimento."}
	if p.Uteis {
		fund = append(fund, "CPC arts. 219, 220 e 224 §3º. Dias úteis e recesso de 20/12 a 20/01.")
	} else {
		fund = append(fund, "Dias corridos. Prorrogação do vencimento conforme CPC art. 224 §1º.")
	}
	for n := 0; n < p.Dias; {
		d = d.AddDate(0, 0, 1)
		if p.Uteis && !util(d, extra) {
			continue
		}
		if n == 0 {
			first = d.Format(time.DateOnly)
		}
		n++
	}
	for !util(d, extra) {
		d = d.AddDate(0, 0, 1)
	}
	if d.Year() > 9999 {
		return 422, invalid
	}
	return 200, obj{"inicio_evento": p.Inicio, "inicio_contagem": first, "vencimento": d.Format(time.DateOnly), "dias": p.Dias, "fundamentos": fund, "aviso": "Confira feriados locais e a data efetiva da intimação."}
}
