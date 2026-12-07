# Import a certificate by its id; synology_certificates lists them. Once the
# configuration's certificate_pem matches what DSM holds, the next apply
# writes nothing.
import {
  to = synology_certificate.app
  id = "AbC123"
}
