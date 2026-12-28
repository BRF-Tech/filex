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

/** `POST /api/auth/password` with `sign_out_devices`: what it ended. All
 *  absent from a server that does not know the field, which signed no device
 *  out. */
export interface PasswordChanged {
  /** Phones and computers signed out, the one asking not among them. */
  devices_signed_out?: number;
  /** The person's other keys, which still work. */
  keys_left?: number;
  /** Their SSH public keys, which still open SFTP. */
  ssh_keys_left?: number;
  /** Their S3 access keys and NFS exports, which still work. */
  s3_keys_left?: number;
  nfs_exports_left?: number;
  /** What `end_all_access` ended; absent from a server that does not know it. */
  access_ended?: { keys: number; ssh_keys: number; s3_keys: number; nfs_exports: number };
}
