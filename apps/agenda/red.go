package agenda

// El servidor de correo lo escribe la persona: sin límites, cualquiera con cuenta podría
// usar la agenda para tantear los puertos del móvil, de la red de casa o de Tailscale.
// Solo se admite IMAP con TLS por el 993 y, con netguard.Dialer, fuera de la red local.

const imapPort = 993

const portMessage = "Solo se admite IMAP con TLS por el puerto 993: desconecta la cuenta y vuelve a añadirla con ese puerto."
