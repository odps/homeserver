// Package juntas dice qué apps se ven dentro de otra, para que las dos pinten la misma barra.
// Siguen siendo apps aparte, con su ruta, sus datos y su permiso: juntarlas no mueve nada, y
// separarlas es quitar «inside» de deploy/apps.json.
//
// La que lleva a las demás usa su Title, su Accent y sus Tabs; las que van dentro ponen Host y
// su Accent.
package juntas

import "homeserver/platform/ui"

// Agenda lleva Hábitos.
var Agenda = ui.Host{
	App: "agenda", Title: "Agenda", Accent: ui.Accent{Light: "#ad411d", Dark: "#fb7a3c"},
	Tabs: []ui.Tab{
		{Key: "agenda", Label: "Agenda", Path: "/", Icon: `<rect x="3.5" y="5" width="17" height="15" rx="2.5"/><path d="M3.5 10h17M8 3v4M16 3v4"/>`},
		{Key: "tareas", Label: "Tareas", Path: "/tareas", Icon: `<circle cx="12" cy="12" r="8.5"/><path d="m8.2 12.3 2.6 2.6 5-5.4"/>`},
		{App: "habitos", Label: "Hábitos", Path: "/", Icon: `<rect x="4" y="4" width="6.5" height="6.5" rx="1.5"/><rect x="13.5" y="4" width="6.5" height="6.5" rx="1.5"/><rect x="4" y="13.5" width="6.5" height="6.5" rx="1.5"/><path d="M14 17l2 2 4-4.5"/>`},
		{Key: "contactos", Label: "Contactos", Path: "/contactos", Icon: `<circle cx="12" cy="8.5" r="3.8"/><path d="M4.5 20c.8-4 3.8-6 7.5-6s6.7 2 7.5 6"/>`},
		{Key: "correo", Label: "Correo", Path: "/correo", Icon: `<rect x="3" y="5.5" width="18" height="13" rx="2.5"/><path d="m3.8 7 8.2 6 8.2-6"/>`},
		{Key: "ajustes", Label: "Ajustes", Path: "/ajustes", Icon: `<path d="M4 7h10M18 7h2M4 17h2M10 17h10"/><circle cx="16" cy="7" r="2.2"/><circle cx="8" cy="17" r="2.2"/>`},
	},
}

// Noticias lleva lo guardado para leer, que es la app «leer».
var Noticias = ui.Host{
	App: "noticias", Title: "Noticias", Accent: ui.Accent{Light: "#48443a", Dark: "#c6c1b5"},
	Tabs: []ui.Tab{
		{Key: "hoy", Label: "Hoy", Path: "/", Icon: `<path d="M4 5h13v13a2 2 0 0 0 2 2H6a2 2 0 0 1-2-2zM17 9h3v9a1.9 1.9 0 0 1-1 2M7.5 9h6M7.5 12.5h6M7.5 16h3.5"/>`},
		{App: "leer", Label: "Guardados", Path: "/", Icon: `<path d="M6.5 4.5h11v15.5L12 16l-5.5 4z"/>`},
		{Key: "dias", Label: "Archivo", Path: "/dias", Icon: `<path d="M4 5.5h16v4H4z"/><path d="M5.5 9.5v9h13v-9"/><path d="M10 13h4"/>`},
		{Key: "ajustes", Label: "Ajustes", Path: "/ajustes", Icon: `<path d="M4 7h9"/><path d="M17 7h3"/><circle cx="15" cy="7" r="2"/><path d="M4 17h3"/><path d="M11 17h9"/><circle cx="9" cy="17" r="2"/>`},
	},
}
