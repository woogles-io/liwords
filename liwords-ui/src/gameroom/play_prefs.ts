// Whether playing tiles asks first, showing the play: Yes, or a second press
// of Play or Enter, plays it. Off unless turned on. Kept in localStorage, so
// it is per device; set in Settings > Preferences.
export const CONFIRM_PLAY_KEY = "confirmPlay";

// Whether a blank on the rack can be given a letter to try, by tapping or
// holding it. Off unless turned on. Kept in localStorage, so it is per device;
// set in Settings > Preferences.
export const BLANK_LETTERS_KEY = "blankLetters";

// Whether the rack after a play keeps the tiles left over as they were
// arranged, with the tiles drawn after them in the usual order, so the two
// can be told apart. Off unless turned on. Kept in localStorage, so it is per
// device; set in Settings > Preferences.
export const DRAWN_APART_KEY = "drawnTilesApart";
