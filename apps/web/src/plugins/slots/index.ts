export { PluginSlot, type PluginSlotProps } from "./PluginSlot";
export {
  createSlotRegistry,
  PluginSlotsProvider,
  useSlotEntries,
  useSlotEnvironment,
  useSlotFilled,
  useSlotRegistry,
  type PluginSlotsProviderProps,
} from "./context";
export { PLUGIN_SLOT_CONTRIBUTIONS, type SlotContribution } from "./contributions";
export {
  SlotRegistry,
  type SlotEntry,
  type SlotLoader,
  type SlotRegistration,
} from "./registry";
export type {
  CharacterSlotProps,
  SlotComponent,
  SlotEnvironment,
  SlotName,
  SlotPropsMap,
} from "./types";
