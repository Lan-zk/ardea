package views

import "github.com/vivaui/viva/gfx"

// Crisp 24x24 vector icons matching the Codex/Orca prototype aesthetic.
var (
	IconLibrary = gfx.Icon{
		ViewBox: 24, Stroke: 1.7, Cap: gfx.CapRound, Join: gfx.JoinRound,
		Commands: []gfx.PathCommand{
			gfx.MoveTo(4, 19.5), gfx.LineTo(4, 5.5), gfx.QuadTo(4, 4, 5.5, 4), gfx.LineTo(19, 4), gfx.LineTo(19, 20), gfx.LineTo(5.5, 20), gfx.QuadTo(4, 20, 4, 18.5),
			gfx.MoveTo(8, 4), gfx.LineTo(8, 20),
		},
	}
	IconWiki = gfx.Icon{
		ViewBox: 24, Stroke: 1.7, Cap: gfx.CapRound, Join: gfx.JoinRound,
		Commands: []gfx.PathCommand{
			gfx.MoveTo(14, 3), gfx.LineTo(6, 3), gfx.QuadTo(4, 3, 4, 5), gfx.LineTo(4, 19), gfx.QuadTo(4, 21, 6, 21), gfx.LineTo(18, 21), gfx.QuadTo(20, 21, 20, 19), gfx.LineTo(20, 9), gfx.ClosePath(),
			gfx.MoveTo(14, 3), gfx.LineTo(14, 9), gfx.LineTo(20, 9),
			gfx.MoveTo(8, 13), gfx.LineTo(16, 13),
			gfx.MoveTo(8, 17), gfx.LineTo(13, 17),
		},
	}
	IconMap = gfx.Icon{
		ViewBox: 24, Stroke: 1.7, Cap: gfx.CapRound, Join: gfx.JoinRound,
		Commands: []gfx.PathCommand{
			gfx.MoveTo(6, 6), gfx.LineTo(12, 12), gfx.LineTo(18, 7),
			gfx.MoveTo(12, 12), gfx.LineTo(12, 19),
			gfx.MoveTo(4, 6), gfx.LineTo(8, 6),
			gfx.MoveTo(16, 7), gfx.LineTo(20, 7),
			gfx.MoveTo(10, 19), gfx.LineTo(14, 19),
		},
	}
	IconOutputs = gfx.Icon{
		ViewBox: 24, Stroke: 1.7, Cap: gfx.CapRound, Join: gfx.JoinRound,
		Commands: []gfx.PathCommand{
			gfx.MoveTo(3, 5), gfx.LineTo(21, 5), gfx.LineTo(21, 16), gfx.LineTo(3, 16), gfx.ClosePath(),
			gfx.MoveTo(8, 20), gfx.LineTo(16, 20),
			gfx.MoveTo(12, 16), gfx.LineTo(12, 20),
		},
	}
	IconHealth = gfx.Icon{
		ViewBox: 24, Stroke: 1.7, Cap: gfx.CapRound, Join: gfx.JoinRound,
		Commands: []gfx.PathCommand{
			gfx.MoveTo(12, 3), gfx.LineTo(20, 6.5), gfx.LineTo(20, 12), gfx.QuadTo(20, 17.5, 12, 21), gfx.QuadTo(4, 17.5, 4, 12), gfx.LineTo(4, 6.5), gfx.ClosePath(),
			gfx.MoveTo(9, 12), gfx.LineTo(11, 14), gfx.LineTo(15.5, 9.5),
		},
	}
	IconPlus = gfx.Icon{
		ViewBox: 24, Stroke: 1.8, Cap: gfx.CapRound, Join: gfx.JoinRound,
		Commands: []gfx.PathCommand{
			gfx.MoveTo(12, 5), gfx.LineTo(12, 19),
			gfx.MoveTo(5, 12), gfx.LineTo(19, 12),
		},
	}
	IconSidebarLeft = gfx.Icon{
		ViewBox: 24, Stroke: 1.7, Cap: gfx.CapRound, Join: gfx.JoinRound,
		Commands: []gfx.PathCommand{
			gfx.MoveTo(4, 4), gfx.LineTo(20, 4), gfx.LineTo(20, 20), gfx.LineTo(4, 20), gfx.ClosePath(),
			gfx.MoveTo(9, 4), gfx.LineTo(9, 20),
		},
	}
	IconPanelRight = gfx.Icon{
		ViewBox: 24, Stroke: 1.7, Cap: gfx.CapRound, Join: gfx.JoinRound,
		Commands: []gfx.PathCommand{
			gfx.MoveTo(4, 4), gfx.LineTo(20, 4), gfx.LineTo(20, 20), gfx.LineTo(4, 20), gfx.ClosePath(),
			gfx.MoveTo(15, 4), gfx.LineTo(15, 20),
		},
	}
	IconSearch = gfx.Icon{
		ViewBox: 24, Stroke: 1.7, Cap: gfx.CapRound, Join: gfx.JoinRound,
		Commands: []gfx.PathCommand{
			gfx.MoveTo(17, 11), gfx.QuadTo(17, 5, 11, 5), gfx.QuadTo(5, 5, 5, 11), gfx.QuadTo(5, 17, 11, 17), gfx.QuadTo(17, 17, 17, 11),
			gfx.MoveTo(15.5, 15.5), gfx.LineTo(20, 20),
		},
	}
	IconMoon = gfx.Icon{
		ViewBox: 24, Stroke: 1.7, Cap: gfx.CapRound, Join: gfx.JoinRound,
		Commands: []gfx.PathCommand{
			gfx.MoveTo(20, 14.5), gfx.QuadTo(18, 15.5, 15.5, 15.5), gfx.QuadTo(9.5, 15.5, 9.5, 9.5), gfx.QuadTo(9.5, 6.5, 11, 4.5), gfx.QuadTo(5, 5.5, 5, 12.5), gfx.QuadTo(5, 19, 12, 19), gfx.QuadTo(18, 19, 20, 14.5),
		},
	}
	IconSun = gfx.Icon{
		ViewBox: 24, Stroke: 1.7, Cap: gfx.CapRound, Join: gfx.JoinRound,
		Commands: []gfx.PathCommand{
			gfx.MoveTo(16, 12), gfx.QuadTo(16, 8, 12, 8), gfx.QuadTo(8, 8, 8, 12), gfx.QuadTo(8, 16, 12, 16), gfx.QuadTo(16, 16, 16, 12),
			gfx.MoveTo(12, 2), gfx.LineTo(12, 4),
			gfx.MoveTo(12, 20), gfx.LineTo(12, 22),
			gfx.MoveTo(2, 12), gfx.LineTo(4, 12),
			gfx.MoveTo(20, 12), gfx.LineTo(22, 12),
		},
	}
	IconSettings = gfx.Icon{
		ViewBox: 24, Stroke: 1.7, Cap: gfx.CapRound, Join: gfx.JoinRound,
		Commands: []gfx.PathCommand{
			gfx.MoveTo(15, 12), gfx.QuadTo(15, 9, 12, 9), gfx.QuadTo(9, 9, 9, 12), gfx.QuadTo(9, 15, 12, 15), gfx.QuadTo(15, 15, 15, 12),
			gfx.MoveTo(10.2, 2.5), gfx.LineTo(13.8, 2.5), gfx.LineTo(14.3, 5.2), gfx.LineTo(16.7, 6.6),
			gfx.LineTo(19.1, 5.8), gfx.LineTo(20.9, 8.9), gfx.LineTo(19.0, 10.7), gfx.LineTo(19.0, 13.3),
			gfx.LineTo(20.9, 15.1), gfx.LineTo(19.1, 18.2), gfx.LineTo(16.7, 17.4), gfx.LineTo(14.3, 18.8),
			gfx.LineTo(13.8, 21.5), gfx.LineTo(10.2, 21.5), gfx.LineTo(9.7, 18.8), gfx.LineTo(7.3, 17.4),
			gfx.LineTo(4.9, 18.2), gfx.LineTo(3.1, 15.1), gfx.LineTo(5.0, 13.3), gfx.LineTo(5.0, 10.7),
			gfx.LineTo(3.1, 8.9), gfx.LineTo(4.9, 5.8), gfx.LineTo(7.3, 6.6), gfx.LineTo(9.7, 5.2),
			gfx.ClosePath(),
		},
	}
	IconMore = gfx.Icon{
		ViewBox: 24, Stroke: 2.2, Cap: gfx.CapRound, Join: gfx.JoinRound,
		Commands: []gfx.PathCommand{
			gfx.MoveTo(5.0, 12), gfx.LineTo(5.6, 12),
			gfx.MoveTo(11.7, 12), gfx.LineTo(12.3, 12),
			gfx.MoveTo(18.4, 12), gfx.LineTo(19.0, 12),
		},
	}
	IconTrash = gfx.Icon{
		ViewBox: 24, Stroke: 1.7, Cap: gfx.CapRound, Join: gfx.JoinRound,
		Commands: []gfx.PathCommand{
			gfx.MoveTo(4, 7), gfx.LineTo(20, 7),
			gfx.MoveTo(9, 7), gfx.LineTo(9.5, 4.2), gfx.QuadTo(9.7, 3.5, 10.5, 3.5), gfx.LineTo(13.5, 3.5), gfx.QuadTo(14.3, 3.5, 14.5, 4.2), gfx.LineTo(15, 7),
			gfx.MoveTo(6.5, 7), gfx.LineTo(7.4, 19.2), gfx.QuadTo(7.6, 20.5, 9, 20.5), gfx.LineTo(15, 20.5), gfx.QuadTo(16.4, 20.5, 16.6, 19.2), gfx.LineTo(17.5, 7),
			gfx.MoveTo(10.5, 11), gfx.LineTo(10.7, 16.5),
			gfx.MoveTo(13.5, 11), gfx.LineTo(13.3, 16.5),
		},
	}
	IconArchive = gfx.Icon{
		ViewBox: 24, Stroke: 1.7, Cap: gfx.CapRound, Join: gfx.JoinRound,
		Commands: []gfx.PathCommand{
			gfx.MoveTo(3, 5), gfx.LineTo(21, 5), gfx.LineTo(21, 9), gfx.LineTo(3, 9), gfx.ClosePath(),
			gfx.MoveTo(5, 9), gfx.LineTo(5, 18.5), gfx.QuadTo(5, 20, 6.5, 20), gfx.LineTo(17.5, 20), gfx.QuadTo(19, 20, 19, 18.5), gfx.LineTo(19, 9),
			gfx.MoveTo(10, 13.5), gfx.LineTo(14, 13.5),
		},
	}
	IconPin = gfx.Icon{
		ViewBox: 24, Stroke: 1.7, Cap: gfx.CapRound, Join: gfx.JoinRound,
		Commands: []gfx.PathCommand{
			gfx.MoveTo(8, 4), gfx.LineTo(16, 4),
			gfx.MoveTo(9.5, 4), gfx.LineTo(9, 10), gfx.LineTo(6.5, 13), gfx.LineTo(17.5, 13), gfx.LineTo(15, 10), gfx.LineTo(14.5, 4),
			gfx.MoveTo(12, 13), gfx.LineTo(12, 20.5),
		},
	}
	IconCopy = gfx.Icon{
		ViewBox: 24, Stroke: 1.7, Cap: gfx.CapRound, Join: gfx.JoinRound,
		Commands: []gfx.PathCommand{
			gfx.MoveTo(9.5, 9), gfx.LineTo(18.5, 9), gfx.QuadTo(20, 9, 20, 10.5), gfx.LineTo(20, 19), gfx.QuadTo(20, 20.5, 18.5, 20.5), gfx.LineTo(9.5, 20.5), gfx.QuadTo(8, 20.5, 8, 19), gfx.LineTo(8, 10.5), gfx.QuadTo(8, 9, 9.5, 9), gfx.ClosePath(),
			gfx.MoveTo(5.5, 15.5), gfx.QuadTo(4, 15.5, 4, 14), gfx.LineTo(4, 5.5), gfx.QuadTo(4, 4, 5.5, 4), gfx.LineTo(14, 4), gfx.QuadTo(15.5, 4, 15.5, 5.5),
		},
	}
	IconBook = gfx.Icon{
		ViewBox: 24, Stroke: 1.7, Cap: gfx.CapRound, Join: gfx.JoinRound,
		Commands: []gfx.PathCommand{
			gfx.MoveTo(2, 5), gfx.QuadTo(7, 4, 12, 6.5), gfx.QuadTo(17, 4, 22, 5), gfx.LineTo(22, 19), gfx.QuadTo(17, 18, 12, 20), gfx.QuadTo(7, 18, 2, 19), gfx.ClosePath(),
			gfx.MoveTo(12, 6.5), gfx.LineTo(12, 20),
		},
	}
	IconFileText = gfx.Icon{
		ViewBox: 24, Stroke: 1.7, Cap: gfx.CapRound, Join: gfx.JoinRound,
		Commands: []gfx.PathCommand{
			gfx.MoveTo(6, 4), gfx.LineTo(15, 4), gfx.LineTo(19, 8), gfx.LineTo(19, 20), gfx.LineTo(6, 20), gfx.ClosePath(),
			gfx.MoveTo(9, 12), gfx.LineTo(16, 12),
			gfx.MoveTo(9, 16), gfx.LineTo(14, 16),
		},
	}
	IconUpload = gfx.Icon{
		ViewBox: 24, Stroke: 1.7, Cap: gfx.CapRound, Join: gfx.JoinRound,
		Commands: []gfx.PathCommand{
			gfx.MoveTo(12, 15), gfx.LineTo(12, 4),
			gfx.MoveTo(8, 8), gfx.LineTo(12, 4), gfx.LineTo(16, 8),
			gfx.MoveTo(4, 16), gfx.LineTo(4, 20), gfx.LineTo(20, 20), gfx.LineTo(20, 16),
		},
	}
	IconSend = gfx.Icon{
		ViewBox: 24, Stroke: 1.7, Cap: gfx.CapRound, Join: gfx.JoinRound,
		Commands: []gfx.PathCommand{
			gfx.MoveTo(21, 3), gfx.LineTo(10, 14),
			gfx.MoveTo(21, 3), gfx.LineTo(14, 21), gfx.LineTo(10, 14), gfx.LineTo(3, 10), gfx.ClosePath(),
		},
	}
	IconCheck = gfx.Icon{
		ViewBox: 24, Stroke: 2.0, Cap: gfx.CapRound, Join: gfx.JoinRound,
		Commands: []gfx.PathCommand{
			gfx.MoveTo(5, 13), gfx.LineTo(10, 18), gfx.LineTo(19, 7),
		},
	}
	IconClose = gfx.Icon{
		ViewBox: 24, Stroke: 1.8, Cap: gfx.CapRound, Join: gfx.JoinRound,
		Commands: []gfx.PathCommand{
			gfx.MoveTo(6, 6), gfx.LineTo(18, 18),
			gfx.MoveTo(18, 6), gfx.LineTo(6, 18),
		},
	}
	IconEdit = gfx.Icon{
		ViewBox: 24, Stroke: 1.7, Cap: gfx.CapRound, Join: gfx.JoinRound,
		Commands: []gfx.PathCommand{
			gfx.MoveTo(15, 5), gfx.LineTo(19, 9), gfx.LineTo(8, 20), gfx.LineTo(4, 20), gfx.LineTo(4, 16), gfx.ClosePath(),
		},
	}
	IconRefresh = gfx.Icon{
		ViewBox: 24, Stroke: 1.7, Cap: gfx.CapRound, Join: gfx.JoinRound,
		Commands: []gfx.PathCommand{
			gfx.MoveTo(20, 11), gfx.QuadTo(19, 5, 12, 5), gfx.QuadTo(6, 5, 4.5, 10),
			gfx.MoveTo(4, 13), gfx.QuadTo(5, 19, 12, 19), gfx.QuadTo(18, 19, 19.5, 14),
		},
	}
	IconSparkles = gfx.Icon{
		ViewBox: 24, Stroke: 1.7, Cap: gfx.CapRound, Join: gfx.JoinRound,
		Commands: []gfx.PathCommand{
			gfx.MoveTo(12, 3), gfx.LineTo(13.8, 8.8), gfx.LineTo(19.5, 10.5), gfx.LineTo(13.8, 12.2), gfx.LineTo(12, 18), gfx.LineTo(10.2, 12.2), gfx.LineTo(4.5, 10.5), gfx.LineTo(10.2, 8.8), gfx.ClosePath(),
		},
	}
	IconDownload = gfx.Icon{
		ViewBox: 24, Stroke: 1.7, Cap: gfx.CapRound, Join: gfx.JoinRound,
		Commands: []gfx.PathCommand{
			gfx.MoveTo(12, 4), gfx.LineTo(12, 15),
			gfx.MoveTo(8, 11), gfx.LineTo(12, 15), gfx.LineTo(16, 11),
			gfx.MoveTo(4, 19), gfx.LineTo(20, 19),
		},
	}
	IconChevronDown = gfx.Icon{
		ViewBox: 24, Stroke: 1.8, Cap: gfx.CapRound, Join: gfx.JoinRound,
		Commands: []gfx.PathCommand{
			gfx.MoveTo(6, 9), gfx.LineTo(12, 15), gfx.LineTo(18, 9),
		},
	}
	IconChevronRight = gfx.Icon{
		ViewBox: 24, Stroke: 1.8, Cap: gfx.CapRound, Join: gfx.JoinRound,
		Commands: []gfx.PathCommand{
			gfx.MoveTo(9, 6), gfx.LineTo(15, 12), gfx.LineTo(9, 18),
		},
	}
	IconSliders = gfx.Icon{
		ViewBox: 24, Stroke: 1.7, Cap: gfx.CapRound, Join: gfx.JoinRound,
		Commands: []gfx.PathCommand{
			gfx.MoveTo(4, 7), gfx.LineTo(20, 7),
			gfx.MoveTo(4, 17), gfx.LineTo(20, 17),
			gfx.MoveTo(9, 4), gfx.LineTo(9, 10),
			gfx.MoveTo(15, 14), gfx.LineTo(15, 20),
		},
	}
	IconCpu = gfx.Icon{
		ViewBox: 24, Stroke: 1.7, Cap: gfx.CapRound, Join: gfx.JoinRound,
		Commands: []gfx.PathCommand{
			gfx.MoveTo(6, 6), gfx.LineTo(18, 6), gfx.LineTo(18, 18), gfx.LineTo(6, 18), gfx.ClosePath(),
			gfx.MoveTo(10, 10), gfx.LineTo(14, 10), gfx.LineTo(14, 14), gfx.LineTo(10, 14), gfx.ClosePath(),
		},
	}
	IconLayers = gfx.Icon{
		ViewBox: 24, Stroke: 1.7, Cap: gfx.CapRound, Join: gfx.JoinRound,
		Commands: []gfx.PathCommand{
			gfx.MoveTo(12, 3), gfx.LineTo(21, 8), gfx.LineTo(12, 13), gfx.LineTo(3, 8), gfx.ClosePath(),
			gfx.MoveTo(3, 13), gfx.LineTo(12, 18), gfx.LineTo(21, 13),
		},
	}
	IconPlug = gfx.Icon{
		ViewBox: 24, Stroke: 1.7, Cap: gfx.CapRound, Join: gfx.JoinRound,
		Commands: []gfx.PathCommand{
			gfx.MoveTo(9, 4), gfx.LineTo(9, 9),
			gfx.MoveTo(15, 4), gfx.LineTo(15, 9),
			gfx.MoveTo(6, 9), gfx.LineTo(18, 9), gfx.LineTo(16, 15), gfx.LineTo(8, 15), gfx.ClosePath(),
			gfx.MoveTo(12, 15), gfx.LineTo(12, 21),
		},
	}
	IconTerminal = gfx.Icon{
		ViewBox: 24, Stroke: 1.7, Cap: gfx.CapRound, Join: gfx.JoinRound,
		Commands: []gfx.PathCommand{
			gfx.MoveTo(4, 17), gfx.LineTo(10, 11), gfx.LineTo(4, 5),
			gfx.MoveTo(12, 19), gfx.LineTo(20, 19),
		},
	}
	IconLock = gfx.Icon{
		ViewBox: 24, Stroke: 1.7, Cap: gfx.CapRound, Join: gfx.JoinRound,
		Commands: []gfx.PathCommand{
			gfx.MoveTo(6, 11), gfx.LineTo(18, 11), gfx.QuadTo(20, 11, 20, 13), gfx.LineTo(20, 19), gfx.QuadTo(20, 21, 18, 21), gfx.LineTo(6, 21), gfx.QuadTo(4, 21, 4, 19), gfx.LineTo(4, 13), gfx.QuadTo(4, 11, 6, 11), gfx.ClosePath(),
			gfx.MoveTo(8, 11), gfx.LineTo(8, 7), gfx.QuadTo(8, 3, 12, 3), gfx.QuadTo(16, 3, 16, 7), gfx.LineTo(16, 11),
		},
	}
	IconUnlock = gfx.Icon{
		ViewBox: 24, Stroke: 1.7, Cap: gfx.CapRound, Join: gfx.JoinRound,
		Commands: []gfx.PathCommand{
			gfx.MoveTo(6, 11), gfx.LineTo(18, 11), gfx.QuadTo(20, 11, 20, 13), gfx.LineTo(20, 19), gfx.QuadTo(20, 21, 18, 21), gfx.LineTo(6, 21), gfx.QuadTo(4, 21, 4, 19), gfx.LineTo(4, 13), gfx.QuadTo(4, 11, 6, 11), gfx.ClosePath(),
			gfx.MoveTo(8, 11), gfx.LineTo(8, 7), gfx.QuadTo(8, 3, 12, 3), gfx.QuadTo(15.5, 3, 15.8, 6.2),
		},
	}
	IconArrowLeft = gfx.Icon{
		ViewBox: 24, Stroke: 1.8, Cap: gfx.CapRound, Join: gfx.JoinRound,
		Commands: []gfx.PathCommand{
			gfx.MoveTo(19, 12), gfx.LineTo(5, 12),
			gfx.MoveTo(11, 6), gfx.LineTo(5, 12), gfx.LineTo(11, 18),
		},
	}
	IconArrowRight = gfx.Icon{
		ViewBox: 24, Stroke: 1.8, Cap: gfx.CapRound, Join: gfx.JoinRound,
		Commands: []gfx.PathCommand{
			gfx.MoveTo(5, 12), gfx.LineTo(19, 12),
			gfx.MoveTo(13, 6), gfx.LineTo(19, 12), gfx.LineTo(13, 18),
		},
	}
)
