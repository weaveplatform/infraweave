# The zone outlives every batch: platforms borrow it, creating and
# destroying only their own records, so a destroy here is refused while
# any batch's record remains.
resource "aws_route53_zone" "lab" {
  name    = var.domain
  comment = "infraweave cloud lab; platforms create and remove their own records"
}

resource "aws_route53_record" "child" {
  for_each = var.child_zones

  zone_id = aws_route53_zone.lab.zone_id
  name    = "${each.key}.${var.domain}"
  type    = "NS"
  ttl     = 3600
  records = each.value
}
