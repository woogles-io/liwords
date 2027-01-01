import { expect, it } from "vitest";
import {
  OMGNumsAlphabet,
  rackToMachineWord,
  runesToMachineWord,
} from "../../constants/alphabets";
import { equationToSayString } from "./blindfold";

it("says OMGNums' tiles one by one, and names a blank", () => {
  expect(
    equationToSayString(
      runesToMachineWord("1⊕?5=[16]", OMGNumsAlphabet),
      OMGNumsAlphabet,
    ),
  ).toBe("1. plus. blank, 5. equals. 16. ");
  expect(
    equationToSayString(
      rackToMachineWord("?135[13]±[×÷]", OMGNumsAlphabet),
      OMGNumsAlphabet,
    ),
  ).toBe("blank, 1. 3. 5. 13. plus or minus. times or divided by. ");
});
