// The pieces' bundle: loaded by the plain way only when a screen first has a
// piece, by an address given at run time, so no other bundle carries it.
import "./pieces.css";
import type { PieceRole } from "../view";
import type { DrawPiece } from "./types";
import { figures } from "./figures";
import { shares } from "./shares";
import { calendar } from "./calendar";
import { groups } from "./groups";

/** How each kind of piece is drawn, by its role: one line for each kind. */
export const draw: Partial<Record<PieceRole, DrawPiece>> = {
  figures,
  shares,
  calendar,
  groups,
};
