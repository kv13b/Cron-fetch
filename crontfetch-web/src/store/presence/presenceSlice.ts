import { createSlice } from '@reduxjs/toolkit'
import type { PayloadAction } from '@reduxjs/toolkit'
import type { Area } from '../../services/nearbyService'
import { logout } from '../auth'

const AREA_KEY = 'myArea'

function loadArea(): Area | null {
  try {
    const saved = JSON.parse(localStorage.getItem(AREA_KEY) ?? 'null')
    if (typeof saved?.lat === 'number' && typeof saved.lng === 'number') return saved
  } catch {
    // storage unavailable or corrupt; use the browser's location
  }
  return null
}

function saveArea(area: Area | null) {
  try {
    if (area) localStorage.setItem(AREA_KEY, JSON.stringify(area))
    else localStorage.removeItem(AREA_KEY)
  } catch {
    // storage unavailable; the area just won't persist across reloads
  }
}

export interface PresenceState {
  // Whether the user has switched on location tracking and match alerts.
  // Deliberately not saved across reloads: tracking stops when the page does,
  // so the user starts offline and chooses to go online again.
  online: boolean
  // The location the user set by hand; null to use the browser's.
  area: Area | null
}

const initialState: PresenceState = { online: false, area: loadArea() }

const presenceSlice = createSlice({
  name: 'presence',
  initialState,
  reducers: {
    setOnline(state, action: PayloadAction<boolean>) {
      state.online = action.payload
    },
    setArea(state, action: PayloadAction<Area | null>) {
      state.area = action.payload
      saveArea(action.payload)
    },
  },
  extraReducers: (builder) => {
    // Don't leave one person's location behind on a shared device.
    builder.addCase(logout, (state) => {
      state.online = false
      state.area = null
      saveArea(null)
    })
  },
})

export const { setArea, setOnline } = presenceSlice.actions
export default presenceSlice.reducer
