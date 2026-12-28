import os
import re

import cairo

PAGE_WIDTH, PAGE_HEIGHT = 612, 792  # 8.5 x 11 inches in points
MARGIN = 50
BOTTOM = PAGE_HEIGHT - 60
ROW_HEIGHT = 22
HEADING_HEIGHT = 34
CHECKBOX_SIZE = 12
NUMBER_RIGHT = 100
NAME_X = 112
RATING_RIGHT = PAGE_WIDTH - MARGIN


def natural_key(name):
    # "Division 10" goes after "Division 2".
    return [
        (0, int(part), "") if part.isdecimal() else (1, 0, part.lower())
        for part in re.split(r"(\d+)", name)
        if part
    ]


class RosterCreator:
    """Makes a checklist of a tournament's players, by division."""

    def __init__(self, tourney):
        self.tourney = tourney

    def set_output_path(self, path):
        self.output_path = path

    def font(self, size, bold=False):
        self.ctx.select_font_face(
            "Noto Sans",
            cairo.FONT_SLANT_NORMAL,
            cairo.FONT_WEIGHT_BOLD if bold else cairo.FONT_WEIGHT_NORMAL,
        )
        self.ctx.set_font_size(size)

    def text(self, x, text, max_width=None):
        if max_width and self.ctx.text_extents(text).x_advance > max_width:
            while text and self.ctx.text_extents(text + "…").x_advance > max_width:
                text = text[:-1]
            text = text.rstrip() + "…"
        self.ctx.move_to(x, self.y)
        self.ctx.show_text(text)

    def text_right(self, right, text):
        self.text(right - self.ctx.text_extents(text).x_advance, text)

    def start_page(self):
        if self.page:
            self.surface.show_page()
        self.page += 1
        self.font(9)
        self.y = PAGE_HEIGHT - 30
        self.text_right(RATING_RIGHT, f"Page {self.page}")
        self.y = 55
        self.font(16, bold=True)
        self.text(
            MARGIN, self.tourney["meta"]["metadata"]["name"], PAGE_WIDTH - 2 * MARGIN
        )

    def draw_heading(self, division, count, continued=False):
        self.y += HEADING_HEIGHT
        self.font(10)
        note = "continued" if continued else f"{count} player{'' if count == 1 else 's'}"
        self.text_right(RATING_RIGHT, note)
        self.font(13, bold=True)
        self.text(MARGIN, division, RATING_RIGHT - MARGIN - 80)
        self.ctx.set_line_width(1)
        self.ctx.move_to(MARGIN, self.y + 6)
        self.ctx.line_to(RATING_RIGHT, self.y + 6)
        self.ctx.stroke()

    def draw_player(self, number, player):
        self.y += ROW_HEIGHT
        self.ctx.set_line_width(0.8)
        self.ctx.rectangle(
            MARGIN + 1, self.y - CHECKBOX_SIZE + 2, CHECKBOX_SIZE, CHECKBOX_SIZE
        )
        self.ctx.stroke()
        self.font(11)
        self.text_right(NUMBER_RIGHT, str(number))
        name = player["id"].split(":", 1)[-1]
        self.text(NAME_X, name, RATING_RIGHT - NAME_X - 70)
        self.text_right(RATING_RIGHT, str(player.get("rating") or "unrated"))

    def gen_roster(self):
        self.surface = cairo.PDFSurface(
            os.path.join(self.output_path, "roster.pdf"), PAGE_WIDTH, PAGE_HEIGHT
        )
        self.ctx = cairo.Context(self.surface)
        self.page = 0
        self.start_page()
        divisions = self.tourney["t"]["divisions"]
        for division in sorted(divisions, key=natural_key):
            persons = divisions[division]["players"]["persons"]
            # Numbers are the seeds that the scoresheets show, so removed
            # players keep theirs.
            players = [
                (i + 1, p) for i, p in enumerate(persons) if not p.get("suspended")
            ]
            # Keep a heading with its first few players.
            needed = HEADING_HEIGHT + min(len(players), 3) * ROW_HEIGHT
            if self.y + needed > BOTTOM:
                self.start_page()
            self.draw_heading(division, len(players))
            for number, player in players:
                if self.y + ROW_HEIGHT > BOTTOM:
                    self.start_page()
                    self.draw_heading(division, len(players), continued=True)
                self.draw_player(number, player)
        self.surface.show_page()
        self.surface.finish()
