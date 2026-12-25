/**
 * Connecting a phone from a QR code (`/api/auth/device/*`), the browser's half.
 */

/** `POST /api/auth/device/start`: the code to show. */
export interface DevicePairingStart {
  id: string;
  /** What the QR holds, for a filex app on this same device. */
  link: string;
  /** The QR, drawn by the server. */
  qr_svg: string;
  /** The address the phone will connect to. */
  address: string;
  /** That address is this computer's own (localhost): no phone reaches it. */
  loopback: boolean;
  /** Seconds the code can be scanned for. */
  expires_in: number;
}

export type DevicePairingState = 'waiting' | 'claimed' | 'allowed' | 'connected' | 'refused' | 'expired';

/** `GET /api/auth/device/{id}`: what became of the code. */
export interface DevicePairing {
  id: string;
  state: DevicePairingState;
  expires_in?: number;
  /** The phone's name for itself, once one scanned the code. */
  name?: string;
  /** While one asks: three numbers, one of them on that phone. The person
   *  picks it (`allowDevice`); a wrong one ends the code. */
  choices?: string[];
  /** Why it was refused, where the browser's answer was the reason. */
  reason?: 'wrong_number';
  /** The key it got, once connected (`GET /api/tokens`). */
  token_id?: number;
}
