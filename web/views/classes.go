package views

import "strconv"

// Class helpers keep templ markup readable. All class strings are literals so
// Tailwind's scanner picks them up from this file too.

func chipClass(tone string) string {
	const base = "grid size-9 shrink-0 place-items-center rounded-[10px] "
	switch tone {
	case "success":
		return base + "bg-success/10 text-success"
	case "warning":
		return base + "bg-warning/10 text-warning"
	case "danger":
		return base + "bg-danger/10 text-danger"
	case "neutral":
		return base + "bg-ink-3/15 text-ink-2"
	default:
		return base + "bg-primary/10 text-primary"
	}
}

func badgeClass(tone string) string {
	const base = "inline-flex items-center gap-1.5 whitespace-nowrap rounded-full px-2.5 py-1 t-caption "
	switch tone {
	case "success":
		return base + "bg-success/10 text-success"
	case "warning":
		return base + "bg-warning/10 text-warning"
	case "danger":
		return base + "bg-danger/10 text-danger"
	case "primary":
		return base + "bg-primary/10 text-primary"
	default:
		return base + "bg-ink-3/15 text-ink-2"
	}
}

func dotClass(tone string) string {
	switch tone {
	case "success":
		return "bg-success"
	case "warning":
		return "bg-warning"
	case "danger":
		return "bg-danger"
	case "primary":
		return "bg-primary"
	default:
		return "bg-ink-3"
	}
}

func trendClass(tone string) string {
	const base = "inline-flex items-center gap-1 rounded-full px-2 py-0.5 "
	if tone == "danger" {
		return base + "bg-danger/10 text-danger"
	}
	return base + "bg-success/10 text-success"
}

func trendIcon(up bool) string {
	if up {
		return "trending-up"
	}
	return "trending-down"
}

func barClass(tone string) string {
	switch tone {
	case "danger":
		return "h-full rounded-full bg-danger"
	case "warning":
		return "h-full rounded-full bg-warning"
	case "success":
		return "h-full rounded-full bg-success"
	default:
		return "h-full rounded-full bg-primary"
	}
}

func flashClass(kind string) string {
	switch kind {
	case "danger":
		return "border-danger/25 bg-danger/10"
	case "warning":
		return "border-warning/25 bg-warning/10"
	default:
		return "border-success/25 bg-success/10"
	}
}

func flashIcon(kind string) string {
	switch kind {
	case "danger":
		return "alert-triangle"
	case "warning":
		return "alert-triangle"
	default:
		return "check-circle"
	}
}

func flashTone(kind string) string {
	switch kind {
	case "danger":
		return "danger"
	case "warning":
		return "warning"
	default:
		return "success"
	}
}

func itoa(n int) string { return strconv.Itoa(n) }

func iconFor(status int) string {
	switch status {
	case 403:
		return "shield"
	case 404:
		return "search"
	default:
		return "alert-triangle"
	}
}

func chipToneFor(status int) string {
	switch status {
	case 403:
		return chipClass("warning")
	case 404:
		return chipClass("primary")
	default:
		return chipClass("danger")
	}
}
